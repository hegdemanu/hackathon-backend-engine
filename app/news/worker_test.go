package news

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hegdemanu/hackathon-backend/app/alert"
	"github.com/hegdemanu/hackathon-backend/app/rule"
	"github.com/hegdemanu/hackathon-backend/internal/store"
	"github.com/hegdemanu/hackathon-backend/internal/twelvedata"
)

type fakeNews []twelvedata.NewsItem

func (f fakeNews) News(context.Context, string, int) ([]twelvedata.NewsItem, error) { return f, nil }

func TestNewsFiresOncePerFreshItem(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "db"), alert.Bucket, SeenBucket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	created := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	items := fakeNews{
		{ID: "n3", Datetime: created.Add(2 * time.Hour), Title: "Apple beats earnings"},
		{ID: "n2", Datetime: created.Add(time.Hour), Title: "Apple opens a store"},
		{ID: "n1", Datetime: created.Add(-time.Hour), Title: "Old news"},
	}
	w := NewWorker(items, NewRepository(db), time.Minute, 2)
	all := mustRule(t, "all", `{"symbols":["AAPL"],"event":{"type":"news"}}`, created)
	earnings := mustRule(t, "earn", `{"symbols":["AAPL"],"event":{"type":"news","match":"EARNINGS"}}`, created)
	w.RuleAdded(all)
	w.RuleAdded(earnings)

	ctx := context.Background()
	w.pollAll(ctx)
	w.pollAll(ctx) // the same items again: no repeats

	alerts, err := alert.NewRepository(db).Since("u1", time.Time{}, 10)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int{}
	for _, a := range alerts {
		got[a.RuleID]++
	}
	if got["all"] != 2 || got["earn"] != 1 || len(alerts) != 3 {
		t.Fatalf("alerts per rule = %v, want all:2 earn:1 (old news never fires)", got)
	}
}

func mustRule(t *testing.T, id, body string, created time.Time) *rule.Rule {
	t.Helper()
	r, err := rule.Parse("u1", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	r.ID, r.CreatedAt = id, created
	return r
}
