package alert

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	bolt "go.etcd.io/bbolt"
)

// Bucket holds alerts keyed by user, then a global sequence number, so one
// user's alerts are contiguous and in detection order.
const Bucket = "alerts"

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
	k := make([]byte, 0, len(a.UserID)+9)
	k = append(k, a.UserID...)
	k = append(k, 0)
	k = binary.BigEndian.AppendUint64(k, seq)
	return b.Put(k, data)
}

type stored struct {
	*Alert
	UserID string `json:"user_id"`
}

// Since returns a user's alerts detected at or after since, oldest first.
func (r *Repository) Since(userID string, since time.Time, limit int) ([]*Alert, error) {
	prefix := append([]byte(userID), 0)
	out := []*Alert{}
	err := r.db.View(func(tx *bolt.Tx) error {
		c := tx.Bucket([]byte(Bucket)).Cursor()
		for k, v := c.Seek(prefix); k != nil && bytes.HasPrefix(k, prefix); k, v = c.Next() {
			var a Alert
			if err := json.Unmarshal(v, &a); err != nil {
				return fmt.Errorf("decode alert: %w", err)
			}
			if a.DetectedAt.Before(since) {
				continue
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
