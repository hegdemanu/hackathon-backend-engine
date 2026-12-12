package rule

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"

	bolt "go.etcd.io/bbolt"
	"golang.org/x/sync/errgroup"
)

// Bucket holds rules keyed by user and rule id.
const Bucket = "rules"

// Repository stores rules.
type Repository struct{ db *bolt.DB }

// NewRepository returns a rule repository on db.
func NewRepository(db *bolt.DB) *Repository { return &Repository{db: db} }

func key(userID, ruleID string) []byte { return []byte(userID + "\x00" + ruleID) }

// ErrUserFull is returned by Insert when the user already has the most
// rules allowed.
var ErrUserFull = errors.New("user has the maximum number of rules")

// Insert writes a new rule unless its user already has maxPerUser rules.
// The count and the write share one transaction, so concurrent creates
// cannot overshoot the limit.
func (r *Repository) Insert(rl *Rule, maxPerUser int) error {
	data, err := json.Marshal(rl)
	if err != nil {
		return err
	}
	return r.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(Bucket))
		if countPrefix(b, []byte(rl.UserID+"\x00")) >= maxPerUser {
			return ErrUserFull
		}
		return b.Put(key(rl.UserID, rl.ID), data)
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

func countPrefix(b *bolt.Bucket, prefix []byte) int {
	n := 0
	c := b.Cursor()
	for k, _ := c.Seek(prefix); k != nil && bytes.HasPrefix(k, prefix); k, _ = c.Next() {
		n++
	}
	return n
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

// loadQueue bounds the stored rules read ahead of the decoders in All.
const loadQueue = 1024

// All calls fn for every stored rule. Rules are decoded on every core, so
// fn is called concurrently and must be safe for that: at millions of rules
// decoding is most of the restart time.
func (r *Repository) All(fn func(*Rule)) error {
	raw := make(chan []byte, loadQueue)
	g, ctx := errgroup.WithContext(context.Background())
	g.Go(func() error {
		defer close(raw)
		return r.db.View(func(tx *bolt.Tx) error {
			return tx.Bucket([]byte(Bucket)).ForEach(func(_, v []byte) error {
				select {
				case raw <- bytes.Clone(v): // v is only valid inside the transaction
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			})
		})
	})
	for range runtime.GOMAXPROCS(0) {
		g.Go(func() error {
			for v := range raw {
				rl, err := decode(v)
				if err != nil {
					return err
				}
				fn(rl)
			}
			return nil
		})
	}
	return g.Wait()
}

func decode(v []byte) (*Rule, error) {
	var rl Rule
	if err := json.Unmarshal(v, &rl); err != nil {
		return nil, fmt.Errorf("decode rule: %w", err)
	}
	rl.Symbols = respell(rl.Symbols)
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

// respell gives symbols saved before rules normalized them (any case) the
// spelling ticks use now, so an old rule keeps matching. Upper case is the
// provider's spelling; EVAL: symbols are kept as stored.
func respell(symbols []string) []string {
	out := symbols[:0]
	seen := make(map[string]bool, len(symbols))
	for _, sym := range symbols {
		sym = NormalizeSymbol(sym, UpperCase{})
		if !seen[sym] {
			seen[sym] = true
			out = append(out, sym)
		}
	}
	return out
}

// SaveAll writes rules in one transaction, for bulk loads.
func (r *Repository) SaveAll(rules []*Rule) error {
	return r.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(Bucket))
		for _, rl := range rules {
			data, err := json.Marshal(rl)
			if err != nil {
				return err
			}
			if err := b.Put(key(rl.UserID, rl.ID), data); err != nil {
				return err
			}
		}
		return nil
	})
}
