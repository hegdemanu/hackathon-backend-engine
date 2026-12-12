package alert

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/hegdemanu/hackathon-backend/internal/obs"
	bolt "go.etcd.io/bbolt"
)

// Bucket is the alert log: every alert keyed by a global sequence number,
// so each insert appends to the end of the B-tree. Random keys (such as
// user, then time) cost about 10x an append in bbolt and get slower as the
// tree grows (docs/QA_GATES.md, boltbench); appends stay flat. Per-user
// reads are served by an in-memory index rebuilt from the log at startup.
const Bucket = "alert_log"

// legacyBucket held alerts keyed by user, detection time and sequence.
// NewRepository moves its alerts into the log once.
const legacyBucket = "user_alerts"

// appendFill packs log pages full: keys only ever grow, so a page is never
// split to make room for an insert in its middle.
const appendFill = 1.0

// Record layout: detection time (unix nanos), the user id's length and
// bytes, then the alert as JSON. The index is rebuilt from this header
// alone, without decoding JSON.
const (
	seqLen        = 8
	nanosLen      = 8
	userLenLen    = 2
	headerLen     = nanosLen + userLenLen
	maxUserIDSize = 1<<(8*userLenLen) - 1
	idPrefix      = "a_"
)

// errBadRecord marks a log record too short for its header.
var errBadRecord = errors.New("alert log: record shorter than its header")

// Repository stores alerts and serves each user's alerts by detection time.
type Repository struct {
	db    *bolt.DB
	index *userIndex
}

// NewRepository returns an alert repository on db. It moves alerts from the
// legacy bucket into the log, then builds the per-user index with one
// sequential scan of the log.
func NewRepository(db *bolt.DB) (*Repository, error) {
	if err := migrateLegacy(db); err != nil {
		return nil, fmt.Errorf("migrate alerts: %w", err)
	}
	r := &Repository{db: db, index: newUserIndex()}
	err := db.View(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte(Bucket)).ForEach(func(k, v []byte) error {
			userID, nanos, _, err := decodeRecord(v)
			if err != nil {
				return err
			}
			r.index.add(userID, ref{nanos: nanos, seq: binary.BigEndian.Uint64(k)})
			return nil
		})
	})
	if err != nil {
		return nil, fmt.Errorf("index alerts: %w", err)
	}
	return r, nil
}

// Insert saves a inside tx and assigns its id. Callers save the rule state
// that caused the alert in the same transaction, which is what makes a
// firing exactly one alert, also across a crash. The alert joins the
// per-user index only once tx commits.
func (r *Repository) Insert(tx *bolt.Tx, a *Alert) error {
	if len(a.UserID) > maxUserIDSize {
		return fmt.Errorf("alert user id is %d bytes, over %d", len(a.UserID), maxUserIDSize)
	}
	b := tx.Bucket([]byte(Bucket))
	b.FillPercent = appendFill
	seq, err := b.NextSequence()
	if err != nil {
		return err
	}
	a.ID = idPrefix + strconv.FormatUint(seq, 10)
	nanos := unixNanos(a.DetectedAt)
	record, err := encodeRecord(a, nanos)
	if err != nil {
		return err
	}
	if err := b.Put(seqKey(seq), record); err != nil {
		return err
	}
	tx.OnCommit(func() {
		r.index.add(a.UserID, ref{nanos: nanos, seq: seq})
		fired(a)
	})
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

// Since returns a user's alerts detected at or after since, oldest first.
func (r *Repository) Since(userID string, since time.Time, limit int) ([]*Alert, error) {
	refs := r.index.since(userID, unixNanos(since), limit)
	out := make([]*Alert, 0, len(refs))
	err := r.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(Bucket))
		for _, rf := range refs {
			v := b.Get(seqKey(rf.seq))
			if v == nil {
				continue
			}
			_, _, body, err := decodeRecord(v)
			if err != nil {
				return err
			}
			var a Alert
			if err := json.Unmarshal(body, &a); err != nil {
				return fmt.Errorf("decode alert: %w", err)
			}
			a.UserID = userID
			out = append(out, &a)
		}
		return nil
	})
	return out, err
}

// Count returns how many alerts are saved.
func (r *Repository) Count() int { return r.index.count() }

// unixNanos maps t to unix nanoseconds. Times before 1970 map to 0: no
// alert is that old, and UnixNano is undefined for the zero time.
func unixNanos(t time.Time) int64 {
	if !t.After(time.Unix(0, 0)) {
		return 0
	}
	return t.UnixNano()
}

func seqKey(seq uint64) []byte {
	return binary.BigEndian.AppendUint64(make([]byte, 0, seqLen), seq)
}

func encodeRecord(a *Alert, nanos int64) ([]byte, error) {
	body, err := json.Marshal(a)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, headerLen+len(a.UserID)+len(body))
	out = binary.BigEndian.AppendUint64(out, uint64(nanos))
	out = binary.BigEndian.AppendUint16(out, uint16(len(a.UserID)))
	out = append(out, a.UserID...)
	return append(out, body...), nil
}

func decodeRecord(v []byte) (userID string, nanos int64, body []byte, err error) {
	if len(v) < headerLen {
		return "", 0, nil, errBadRecord
	}
	nanos = int64(binary.BigEndian.Uint64(v))
	n := int(binary.BigEndian.Uint16(v[nanosLen:]))
	if len(v) < headerLen+n {
		return "", 0, nil, errBadRecord
	}
	return string(v[headerLen : headerLen+n]), nanos, v[headerLen+n:], nil
}

// migrateLegacy moves alerts from the legacy user-keyed bucket into the log
// under their old sequence numbers, so alert ids stay the same, and drops
// the legacy bucket. It is a no-op once that bucket is gone.
func migrateLegacy(db *bolt.DB) error {
	return db.Update(func(tx *bolt.Tx) error {
		old := tx.Bucket([]byte(legacyBucket))
		if old == nil {
			return nil
		}
		dst, err := tx.CreateBucketIfNotExists([]byte(Bucket))
		if err != nil {
			return err
		}
		maxSeq := old.Sequence()
		err = old.ForEach(func(k, v []byte) error {
			if len(k) < seqLen {
				return nil
			}
			var s legacyRecord
			if err := json.Unmarshal(v, &s); err != nil {
				return fmt.Errorf("decode legacy alert: %w", err)
			}
			s.Alert.UserID = s.UserID
			seq := binary.BigEndian.Uint64(k[len(k)-seqLen:])
			maxSeq = max(maxSeq, seq)
			record, err := encodeRecord(&s.Alert, unixNanos(s.DetectedAt))
			if err != nil {
				return err
			}
			return dst.Put(seqKey(seq), record)
		})
		if err != nil {
			return err
		}
		if err := dst.SetSequence(max(dst.Sequence(), maxSeq)); err != nil {
			return err
		}
		return tx.DeleteBucket([]byte(legacyBucket))
	})
}

// legacyRecord is an alert as the legacy bucket stored it.
type legacyRecord struct {
	Alert
	UserID string `json:"user_id"`
}
