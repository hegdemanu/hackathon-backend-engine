package alert

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/hegdemanu/hackathon-backend/internal/obs"
	bolt "go.etcd.io/bbolt"
)

// Bucket holds alerts keyed by user, detection time and a global sequence
// number, so one user's alerts are contiguous and in detection order and a
// poll seeks straight to its since time instead of scanning the user's
// history. The sequence keeps alerts detected in the same nanosecond apart.
const Bucket = "user_alerts"

// keySep ends the user id inside a key. User ids cannot contain it.
const keySep = 0

// userPrefix is the start of every key of userID's alerts.
func userPrefix(userID string) []byte {
	return append([]byte(userID), keySep)
}

// timeKey is the smallest key of userID's alerts detected at or after at.
// Times before 1970 map to the first key: no alert is that old, and
// UnixNano is undefined for the zero time.
func timeKey(userID string, at time.Time) []byte {
	var nanos uint64
	if at.After(time.Unix(0, 0)) {
		nanos = uint64(at.UnixNano())
	}
	return binary.BigEndian.AppendUint64(userPrefix(userID), nanos)
}

// Repository stores alerts.
type Repository struct{ db *bolt.DB }

// NewRepository returns an alert repository on db.
func NewRepository(db *bolt.DB) *Repository { return &Repository{db: db} }

// Insert saves a inside tx and assigns its id. Callers save the rule state
// that caused the alert in the same transaction, which is what makes a
// firing exactly one alert, also across a crash.
func Insert(tx *bolt.Tx, a *Alert) error {
	b := tx.Bucket([]byte(Bucket))
	seq, err := b.NextSequence()
	if err != nil {
		return err
	}
	a.ID = "a_" + strconv.FormatUint(seq, 10)
	data, err := json.Marshal(stored{Alert: a, UserID: a.UserID})
	if err != nil {
		return err
	}
	if err := b.Put(binary.BigEndian.AppendUint64(timeKey(a.UserID, a.DetectedAt), seq), data); err != nil {
		return err
	}
	tx.OnCommit(func() { fired(a) })
	return nil
}

// fired records a committed alert. It runs only after the transaction
// commits, so a rolled-back or retried batch is never counted twice. One
// line per alert is debug level: at scale alerts outnumber what a log
// pipeline should carry, and the per-minute stats line has the count.
func fired(a *Alert) {
	obs.AlertsFired.Inc()
	slog.Debug("alert fired", "alert_id", a.ID, "user_id", a.UserID, "rule_id", a.RuleID,
		"symbol", a.Symbol, "triggered_at", a.TriggeredAt, "detect_lag_ms", a.DetectedAt.Sub(a.TriggeredAt).Milliseconds())
}

type stored struct {
	*Alert
	UserID string `json:"user_id"`
}

// Since returns a user's alerts detected at or after since, oldest first.
func (r *Repository) Since(userID string, since time.Time, limit int) ([]*Alert, error) {
	prefix := userPrefix(userID)
	out := []*Alert{}
	err := r.db.View(func(tx *bolt.Tx) error {
		c := tx.Bucket([]byte(Bucket)).Cursor()
		for k, v := c.Seek(timeKey(userID, since)); k != nil && bytes.HasPrefix(k, prefix); k, v = c.Next() {
			var a Alert
			if err := json.Unmarshal(v, &a); err != nil {
				return fmt.Errorf("decode alert: %w", err)
			}
			a.UserID = userID
			out = append(out, &a)
			if len(out) >= limit {
				break
			}
		}
		return nil
	})
	return out, err
}
