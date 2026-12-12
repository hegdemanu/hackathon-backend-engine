package daily

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/hegdemanu/hackathon-backend/app/alert"
	"github.com/hegdemanu/hackathon-backend/app/rule"
	"github.com/hegdemanu/hackathon-backend/internal/store"
)

func TestWorkerFiresOncePerCandle(t *testing.T) {
	var fx fixture
	readJSON(t, "testdata/public_candles.json", &fx)
	db, err := store.Open(filepath.Join(t.TempDir(), "db"), alert.Bucket, StateBucket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	loader := NewLoader(&fx)
	loader.now = func() time.Time { return time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC) }
	w := NewWorker(loader, NewRepository(db, newAlerts(t, db)), time.Hour, 2)
	// Both prices are below 1000 on the latest candle, so the rule is true.
	r, err := rule.Parse("u1", bytes.NewReader([]byte(`{"symbols":["AAPL","MSFT"],
		"condition":{"all":[{"left":{"price":{}},"op":"lt","right":{"value":1000}},
		{"left":{"indicator":{"name":"rsi","interval":"1day","time_period":14}},"op":"gt","right":{"value":0}}]}}`)))
	if err != nil {
		t.Fatal(err)
	}
	r.ID = "r1"
	w.RuleAdded(r)
	ctx := context.Background()
	w.checkAll(ctx)
	w.checkAll(ctx) // same candle: evaluated once

	alerts, err := newAlerts(t, db).Since("u1", time.Time{}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(alerts) != 2 {
		t.Fatalf("got %d alerts, want one per symbol", len(alerts))
	}
	for _, a := range alerts {
		if a.TriggeredAt.Format(dateLayout) != "2026-12-11" {
			t.Errorf("%s triggered_at %s, want the latest closed candle 2026-12-11", a.Symbol, a.TriggeredAt)
		}
	}

	w.RuleDeleted(r)
	if st, _ := NewRepository(db, nil).get("r1", "AAPL"); st.Date != "" {
		t.Fatalf("state kept after delete: %+v", st)
	}
}
