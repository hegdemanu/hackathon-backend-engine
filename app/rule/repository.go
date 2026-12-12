package rule

import (
	"bytes"
	"encoding/json"
	"fmt"

	bolt "go.etcd.io/bbolt"
)

// Bucket holds rules keyed by user and rule id.
const Bucket = "rules"

// Repository stores rules.
type Repository struct{ db *bolt.DB }

// NewRepository returns a rule repository on db.
func NewRepository(db *bolt.DB) *Repository { return &Repository{db: db} }

func key(userID, ruleID string) []byte { return []byte(userID + "\x00" + ruleID) }

// Save writes r.
func (r *Repository) Save(rl *Rule) error {
	data, err := json.Marshal(rl)
	if err != nil {
		return err
	}
	return r.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte(Bucket)).Put(key(rl.UserID, rl.ID), data)
	})
}

// Delete removes a rule and reports whether it existed.
func (r *Repository) Delete(userID, ruleID string) (bool, error) {
	found := false
	err := r.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(Bucket))
		k := key(userID, ruleID)
		if b.Get(k) == nil {
			return nil
		}
		found = true
		return b.Delete(k)
	})
	return found, err
}

// ListByUser returns a user's rules, oldest first.
func (r *Repository) ListByUser(userID string) ([]*Rule, error) {
	prefix := []byte(userID + "\x00")
	var out []*Rule
	err := r.db.View(func(tx *bolt.Tx) error {
		c := tx.Bucket([]byte(Bucket)).Cursor()
		for k, v := c.Seek(prefix); k != nil && bytes.HasPrefix(k, prefix); k, v = c.Next() {
			rl, err := decode(v)
			if err != nil {
				return err
			}
			out = append(out, rl)
		}
		return nil
	})
	return out, err
}

// CountByUser returns how many rules a user has.
func (r *Repository) CountByUser(userID string) (int, error) {
	prefix := []byte(userID + "\x00")
	n := 0
	err := r.db.View(func(tx *bolt.Tx) error {
		c := tx.Bucket([]byte(Bucket)).Cursor()
		for k, _ := c.Seek(prefix); k != nil && bytes.HasPrefix(k, prefix); k, _ = c.Next() {
			n++
		}
		return nil
	})
	return n, err
}

// Get returns one rule, or nil when it does not exist.
func (r *Repository) Get(userID, ruleID string) (*Rule, error) {
	var out *Rule
	err := r.db.View(func(tx *bolt.Tx) error {
		v := tx.Bucket([]byte(Bucket)).Get(key(userID, ruleID))
		if v == nil {
			return nil
		}
		var err error
		out, err = decode(v)
		return err
	})
	return out, err
}

// All calls fn for every stored rule.
func (r *Repository) All(fn func(*Rule)) error {
	return r.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte(Bucket)).ForEach(func(_, v []byte) error {
			rl, err := decode(v)
			if err != nil {
				return err
			}
			fn(rl)
			return nil
		})
	})
}

func decode(v []byte) (*Rule, error) {
	var rl Rule
	if err := json.Unmarshal(v, &rl); err != nil {
		return nil, fmt.Errorf("decode rule: %w", err)
	}
	if rl.Event != nil {
		return &rl, nil
	}
	cond, err := ParseCondition(rl.Raw)
	if err != nil {
		return nil, fmt.Errorf("stored rule %s: %w", rl.ID, err)
	}
	rl.Condition = cond
	return &rl, nil
}
