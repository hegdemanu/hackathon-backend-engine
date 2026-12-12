package rule

import (
	"errors"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/hegdemanu/hackathon-backend/internal/store"
)

func TestInsertNeverOvershootsTheLimitUnderConcurrency(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "db"), Bucket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	repo := NewRepository(db)
	const limit, attempts = 5, 40

	var wg sync.WaitGroup
	var mu sync.Mutex
	saved := 0
	for range attempts {
		wg.Go(func() {
			err := repo.Insert(&Rule{UserID: "u1", ID: newID()}, limit)
			switch {
			case err == nil:
				mu.Lock()
				saved++
				mu.Unlock()
			case !errors.Is(err, ErrUserFull):
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if saved != limit {
		t.Fatalf("saved %d rules, want exactly the limit %d", saved, limit)
	}
}

func TestStoredLowercaseSymbolsLoadInTickSpelling(t *testing.T) {
	got := respell([]string{"btc/usd", "BTC/USD", " aapl ", "EVAL:mixedCase"})
	want := []string{"BTC/USD", "AAPL", "EVAL:mixedCase"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}
