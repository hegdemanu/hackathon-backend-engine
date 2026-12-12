package daily

import (
	"encoding/json"

	"github.com/hegdemanu/hackathon-backend/app/alert"
	bolt "go.etcd.io/bbolt"
)

// StateBucket holds, per rule and symbol, the last candle evaluated and
// whether the condition was true on it.
const StateBucket = "daily_state"

type state struct {
	Date   string `json:"date"`
	Active bool   `json:"active"`
}

// Repository stores daily rule state.
type Repository struct {
	db     *bolt.DB
	alerts *alert.Repository
}

// NewRepository returns a daily state repository on db that saves alerts to
// alerts.
func NewRepository(db *bolt.DB, alerts *alert.Repository) *Repository {
	return &Repository{db: db, alerts: alerts}
}

func stateKey(ruleID, sym string) []byte { return []byte(ruleID + "\x00" + sym) }

func (r *Repository) get(ruleID, sym string) (state, error) {
	var st state
	err := r.db.View(func(tx *bolt.Tx) error {
		v := tx.Bucket([]byte(StateBucket)).Get(stateKey(ruleID, sym))
		if v == nil {
			return nil
		}
		return json.Unmarshal(v, &st)
	})
	return st, err
}

// save writes the new state and, when the rule fired, its alert in one
// transaction: an alert is never repeated or lost across a crash.
func (r *Repository) save(ruleID, sym string, st state, fired *alert.Alert) error {
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return r.db.Update(func(tx *bolt.Tx) error {
		if fired != nil {
			if err := r.alerts.Insert(tx, fired); err != nil {
				return err
			}
		}
		return tx.Bucket([]byte(StateBucket)).Put(stateKey(ruleID, sym), data)
	})
}

func (r *Repository) delete(ruleID string, symbols []string) error {
	return r.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(StateBucket))
		for _, sym := range symbols {
			if err := b.Delete(stateKey(ruleID, sym)); err != nil {
				return err
			}
		}
		return nil
	})
}
