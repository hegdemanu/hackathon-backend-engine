package news

import (
	"bytes"

	"github.com/hegdemanu/hackathon-backend/app/alert"
	bolt "go.etcd.io/bbolt"
)

// SeenBucket records, per (rule, symbol), which news items that rule has
// already accounted for: items that fired, and items that were already out
// when the rule started watching. That is what makes an item fire once per
// rule, also across restarts and overlapping polls.
const SeenBucket = "news_seen"

// baselineItemID marks a (rule, symbol) whose baseline is recorded. API item
// ids are never empty, so it cannot collide with one.
const baselineItemID = ""

// Repository stores which items each rule has seen.
type Repository struct {
	db     *bolt.DB
	alerts *alert.Repository
}

// NewRepository returns a news repository on db that saves alerts to alerts.
func NewRepository(db *bolt.DB, alerts *alert.Repository) *Repository {
	return &Repository{db: db, alerts: alerts}
}

func seenKey(ruleID, sym, itemID string) []byte {
	return []byte(ruleID + "\x00" + sym + "\x00" + itemID)
}

// baselined reports whether the rule's baseline for sym is recorded.
func (r *Repository) baselined(ruleID, sym string) (bool, error) {
	found := false
	err := r.db.View(func(tx *bolt.Tx) error {
		found = tx.Bucket([]byte(SeenBucket)).Get(seenKey(ruleID, sym, baselineItemID)) != nil
		return nil
	})
	return found, err
}

// saveBaseline records itemIDs as seen without alerting, together with the
// baseline marker, in one transaction.
func (r *Repository) saveBaseline(ruleID, sym string, itemIDs []string) error {
	return r.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(SeenBucket))
		for _, id := range itemIDs {
			if err := b.Put(seenKey(ruleID, sym, id), []byte{1}); err != nil {
				return err
			}
		}
		return b.Put(seenKey(ruleID, sym, baselineItemID), []byte{1})
	})
}

// fire saves the alert unless the item was already seen by the rule, in one
// transaction with the seen mark. It reports whether the alert was saved.
func (r *Repository) fire(a *alert.Alert, itemID string) (bool, error) {
	// Most polls see items the rule already saw: a read transaction answers
	// those without a disk write.
	seen := false
	if err := r.db.View(func(tx *bolt.Tx) error {
		seen = tx.Bucket([]byte(SeenBucket)).Get(seenKey(a.RuleID, a.Symbol, itemID)) != nil
		return nil
	}); err != nil || seen {
		return false, err
	}
	saved := false
	err := r.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(SeenBucket))
		k := seenKey(a.RuleID, a.Symbol, itemID)
		if b.Get(k) != nil {
			return nil
		}
		if err := r.alerts.Insert(tx, a); err != nil {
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
