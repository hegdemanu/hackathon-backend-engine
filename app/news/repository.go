package news

import (
	"bytes"

	"github.com/hegdemanu/hackathon-backend/app/alert"
	bolt "go.etcd.io/bbolt"
)

// SeenBucket records each (rule, symbol, news item) that fired, so an item
// fires once per rule even across restarts and overlapping polls.
const SeenBucket = "news_seen"

// Repository stores which items fired.
type Repository struct{ db *bolt.DB }

// NewRepository returns a news repository on db.
func NewRepository(db *bolt.DB) *Repository { return &Repository{db: db} }

func seenKey(ruleID, sym, itemID string) []byte {
	return []byte(ruleID + "\x00" + sym + "\x00" + itemID)
}

// fire saves the alert unless the item already fired for the rule, in one
// transaction. It reports whether the alert was saved.
func (r *Repository) fire(a *alert.Alert, itemID string) (bool, error) {
	saved := false
	err := r.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(SeenBucket))
		k := seenKey(a.RuleID, a.Symbol, itemID)
		if b.Get(k) != nil {
			return nil
		}
		if err := alert.Insert(tx, a); err != nil {
			return err
		}
		saved = true
		return b.Put(k, []byte{1})
	})
	return saved, err
}

func (r *Repository) delete(ruleID string) error {
	prefix := []byte(ruleID + "\x00")
	return r.db.Update(func(tx *bolt.Tx) error {
		c := tx.Bucket([]byte(SeenBucket)).Cursor()
		for k, _ := c.Seek(prefix); k != nil && bytes.HasPrefix(k, prefix); k, _ = c.Seek(prefix) {
			if err := c.Delete(); err != nil {
				return err
			}
		}
		return nil
	})
}
