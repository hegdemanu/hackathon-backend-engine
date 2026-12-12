package stream

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/hegdemanu/hackathon-backend/app/rule"
	bolt "go.etcd.io/bbolt"
)

const liveCross = `{"symbols":["BTC/USD"],"condition":{"left":{"price":{}},"op":"crosses_above","right":{"value":10}}}`

// Live ticks go through the shard workers and the committer. Shutting down
// must save every alert already detected, and the market state with it.
func TestShutdownSavesQueuedAlerts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db")
	db := openDB(t, path)
	svc := NewService(db, newAlerts(t, db))
	svc.RuleAdded(newRule(t, "cross", liveCross))
	const crossings = 50
	live := ticks("BTC/USD", zigzag(crossings)...)
	var handled sync.WaitGroup
	handled.Add(len(live))
	svc.Observe(func(time.Duration) { handled.Done() })
	ctx, cancel := context.WithCancel(context.Background())
	svc.Start(ctx, 4, time.Hour) // the flusher never runs before shutdown

	for _, tk := range live {
		tk.Received = time.Now()
		svc.Submit(ctx, tk)
	}
	handled.Wait()
	cancel()
	svc.Wait()

	if got := len(alertsOf(t, db)); got != crossings {
		t.Fatalf("got %d alerts, want %d", got, crossings)
	}
	restarted := NewService(db, newAlerts(t, db))
	restarted.RuleAdded(newRule(t, "cross", liveCross))
	st := restarted.lookup("BTC/USD")
	if price, _ := st.value(rule.PriceKey); !st.hasTick || price != 11 {
		t.Fatalf("price after restart = %v, want the last tick's 11 saved", price)
	}
}

// zigzag returns prices that cross 10 upwards n times, ending above it.
func zigzag(n int) []float64 {
	out := make([]float64, 0, 2*n)
	for range n {
		out = append(out, 9, 11)
	}
	return out
}

// An upgrade from rule-first state keys keeps every active flag.
func TestMigrateStateKeepsActiveFlags(t *testing.T) {
	db := openDB(t, filepath.Join(t.TempDir(), "db"))
	err := db.Update(func(tx *bolt.Tx) error {
		b, err := tx.CreateBucket([]byte(legacyStateBucket))
		if err != nil {
			return err
		}
		return b.Put([]byte("r1\x00BTC/USD"), []byte{1})
	})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 { // the second run finds nothing to do
		if err := MigrateState(db); err != nil {
			t.Fatal(err)
		}
	}
	svc := NewService(db, newAlerts(t, db))
	if !svc.loadActive("r1", "BTC/USD") {
		t.Fatal("the active flag was lost in the migration")
	}
}
