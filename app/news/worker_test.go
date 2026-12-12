package news

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hegdemanu/hackathon-backend/app/alert"
	"github.com/hegdemanu/hackathon-backend/app/rule"
	"github.com/hegdemanu/hackathon-backend/internal/store"
	"github.com/hegdemanu/hackathon-backend/internal/twelvedata"
	bolt "go.etcd.io/bbolt"
)

const (
	testUser   = "u1"
	testSymbol = "AAPL"
)

var created = time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

// fakeNews serves its items newest first, paged like the API, and counts
// the pages it was asked for.
type fakeNews struct {
	mu    sync.Mutex
	items []twelvedata.NewsItem
	calls int
}

func (f *fakeNews) set(items ...twelvedata.NewsItem) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.items = items
}

func (f *fakeNews) News(_ context.Context, _ string, size, page int) ([]twelvedata.NewsItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	from := (page - 1) * size
	if from >= len(f.items) {
		return nil, nil
	}
	return append([]twelvedata.NewsItem(nil), f.items[from:min(from+size, len(f.items))]...), nil
}

func item(id string, at time.Time, title string) twelvedata.NewsItem {
	return twelvedata.NewsItem{ID: id, Datetime: at, Title: title}
}

func openDB(t *testing.T, path string) *bolt.DB {
	t.Helper()
	db, err := store.Open(path, alert.Bucket, SeenBucket)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func newDB(t *testing.T) *bolt.DB {
	t.Helper()
	db := openDB(t, filepath.Join(t.TempDir(), "db"))
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func mustRule(t *testing.T, id, body string) *rule.Rule {
	t.Helper()
	r, err := rule.Parse(testUser, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	r.ID, r.CreatedAt = id, created
	return r
}

func newsRule(t *testing.T, id string) *rule.Rule {
	return mustRule(t, id, `{"symbols":["`+testSymbol+`"],"event":{"type":"news"}}`)
}

// fired returns the alerted item headlines per rule.
func fired(t *testing.T, db *bolt.DB) map[string][]string {
	t.Helper()
	alerts, err := newAlerts(t, db).Since(testUser, time.Time{}, 1000)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]string{}
	for _, a := range alerts {
		got[a.RuleID] = append(got[a.RuleID], a.Message)
	}
	return got
}

func TestNewsFiresOncePerFreshItem(t *testing.T) {
	db := newDB(t)
	src := &fakeNews{}
	src.set(
		item("n3", created.Add(2*time.Hour), "Apple beats earnings"),
		item("n2", created.Add(time.Hour), "Apple opens a store"),
		item("n1", created.Add(-time.Hour), "Old news"),
	)
	w := NewWorker(src, NewRepository(db, newAlerts(t, db)), time.Minute, 2)
	w.RuleAdded(newsRule(t, "all"))
	w.RuleAdded(mustRule(t, "earn", `{"symbols":["AAPL"],"event":{"type":"news","match":"EARNINGS"}}`))

	ctx := context.Background()
	w.pollAll(ctx)
	w.pollAll(ctx) // the same items again: no repeats

	got := fired(t, db)
	if len(got["all"]) != 2 || len(got["earn"]) != 1 || got["earn"][0] != "Apple beats earnings" {
		t.Fatalf("alerts = %v, want all: 2 fresh items, earn: the earnings headline; old news never fires", got)
	}
}

// A release reaches the API minutes after its datetime. One dated just
// before the rule was created, but not out yet when the rule first looked,
// is still news to that rule.
func TestNewsLatePublishedItemFires(t *testing.T) {
	db := newDB(t)
	src := &fakeNews{}
	src.set(item("old", created.Add(-time.Hour), "Already out"))
	w := NewWorker(src, NewRepository(db, newAlerts(t, db)), time.Minute, 1)
	w.RuleAdded(newsRule(t, "r"))
	ctx := context.Background()
	w.pollAll(ctx)

	src.set(
		item("late", created.Add(-2*time.Minute), "Published late"),
		item("old", created.Add(-time.Hour), "Already out"),
	)
	w.pollAll(ctx)

	if got := fired(t, db)["r"]; len(got) != 1 || got[0] != "Published late" {
		t.Fatalf("alerts = %v, want only the late-published item", got)
	}
}

func TestNewsBackfillNeverFires(t *testing.T) {
	db := newDB(t)
	src := &fakeNews{}
	w := NewWorker(src, NewRepository(db, newAlerts(t, db)), time.Minute, 1)
	w.RuleAdded(newsRule(t, "r"))
	ctx := context.Background()
	w.pollAll(ctx)

	src.set(item("backfill", created.Add(-maxPublishDelay-time.Hour), "Two days old"))
	w.pollAll(ctx)

	if got := fired(t, db); len(got) != 0 {
		t.Fatalf("alerts = %v, want none for an item older than %v before the rule", got, maxPublishDelay)
	}
}

// After a restart the baseline and the fired items come from disk: nothing
// fires twice, and items new since the baseline still fire.
func TestNewsSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db")
	ctx := context.Background()
	src := &fakeNews{}
	src.set(
		item("fresh", created.Add(time.Hour), "Fresh"),
		item("old", created.Add(-time.Hour), "Already out"),
	)

	db := openDB(t, path)
	w := NewWorker(src, NewRepository(db, newAlerts(t, db)), time.Minute, 1)
	w.RuleAdded(newsRule(t, "r"))
	w.pollAll(ctx)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	src.set(
		item("fresh", created.Add(time.Hour), "Fresh"),
		item("late", created.Add(-time.Minute), "Published late"),
		item("old", created.Add(-time.Hour), "Already out"),
	)
	db = openDB(t, path)
	t.Cleanup(func() { _ = db.Close() })
	w = NewWorker(src, NewRepository(db, newAlerts(t, db)), time.Minute, 1)
	w.RuleAdded(newsRule(t, "r"))
	w.pollAll(ctx)

	got := fired(t, db)["r"]
	if len(got) != 2 || got[0] != "Fresh" || got[1] != "Published late" {
		t.Fatalf("alerts = %v, want Fresh once, then Published late", got)
	}
}

// More items than one page since the last poll: the worker pages back, and
// a quiet poll after that reads one page only.
func TestNewsPagesBackToLastPoll(t *testing.T) {
	db := newDB(t)
	src := &fakeNews{}
	const burst = itemsPerPage + itemsPerPage/2
	items := make([]twelvedata.NewsItem, burst)
	for i := range items {
		items[i] = item(fmt.Sprintf("n%d", burst-i), created.Add(time.Duration(burst-i)*time.Minute), "burst")
	}
	src.set(items...)
	w := NewWorker(src, NewRepository(db, newAlerts(t, db)), time.Minute, 1)
	w.RuleAdded(newsRule(t, "r"))
	ctx := context.Background()

	w.pollAll(ctx)
	if got := len(fired(t, db)["r"]); got != burst {
		t.Fatalf("alerts = %d, want all %d items across pages", got, burst)
	}
	if src.calls != 2 {
		t.Fatalf("first poll read %d pages, want 2", src.calls)
	}

	src.calls = 0
	w.pollAll(ctx)
	if src.calls != 1 {
		t.Fatalf("quiet poll read %d pages, want 1", src.calls)
	}
}

func TestNewsDeletedRuleStopsAndForgets(t *testing.T) {
	db := newDB(t)
	src := &fakeNews{}
	w := NewWorker(src, NewRepository(db, newAlerts(t, db)), time.Minute, 1)
	r := newsRule(t, "r")
	w.RuleAdded(r)
	ctx := context.Background()
	w.pollAll(ctx)
	w.RuleDeleted(r)

	src.set(item("n1", created.Add(time.Hour), "After delete"))
	w.pollAll(ctx)
	if got := fired(t, db); len(got) != 0 {
		t.Fatalf("alerts = %v, want none after delete", got)
	}
	err := db.View(func(tx *bolt.Tx) error {
		if k, _ := tx.Bucket([]byte(SeenBucket)).Cursor().First(); k != nil {
			return fmt.Errorf("seen state left behind: %q", k)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A new rule's symbol is polled right away, not at the next scheduled poll.
func TestNewsNewRulePollsImmediately(t *testing.T) {
	db := newDB(t)
	src := &fakeNews{}
	src.set(item("n1", created.Add(time.Hour), "Fresh"))
	w := NewWorker(src, NewRepository(db, newAlerts(t, db)), time.Hour, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()

	w.RuleAdded(newsRule(t, "r"))
	deadline := time.Now().Add(5 * time.Second)
	for len(fired(t, db)["r"]) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("new rule was not polled before the next scheduled poll")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
}
