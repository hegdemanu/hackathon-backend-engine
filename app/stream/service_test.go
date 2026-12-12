package stream

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hegdemanu/hackathon-backend/app/alert"
	"github.com/hegdemanu/hackathon-backend/app/rule"
	"github.com/hegdemanu/hackathon-backend/internal/apperr"
	"github.com/hegdemanu/hackathon-backend/internal/store"
	bolt "go.etcd.io/bbolt"
)

var t0 = time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)

func openDB(t *testing.T, path string) *bolt.DB {
	t.Helper()
	db, err := store.Open(path, rule.Bucket, alert.Bucket, StateBucket, SymbolBucket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func newRule(t *testing.T, id, body string) *rule.Rule {
	t.Helper()
	r, err := rule.Parse("u1", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	r.ID = id
	return r
}

func ticks(sym string, prices ...float64) []Tick {
	out := make([]Tick, len(prices))
	for i, p := range prices {
		out[i] = Tick{Symbol: sym, Price: p, Time: t0.Add(time.Duration(i) * time.Second)}
	}
	return out
}

func alertsOf(t *testing.T, db *bolt.DB) []*alert.Alert {
	t.Helper()
	a, err := newAlerts(t, db).Since("u1", time.Time{}, 1000)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

const (
	alwaysTrue = `{"symbols":["EVAL:A"],"condition":{"left":{"price":{}},"op":"gt","right":{"value":0}}}`
	crossAbove = `{"symbols":["EVAL:A"],"condition":{"left":{"price":{}},"op":"crosses_above","right":{"value":10}}}`
	below      = `{"symbols":["EVAL:A"],"condition":{"left":{"price":{}},"op":"lt","right":{"value":10}}}`
)

func TestFireOnceAndRearm(t *testing.T) {
	db := openDB(t, filepath.Join(t.TempDir(), "db"))
	svc := NewService(db, newAlerts(t, db))
	svc.now = func() time.Time { return t0.Add(time.Hour) }
	svc.RuleAdded(newRule(t, "true", alwaysTrue))
	svc.RuleAdded(newRule(t, "cross", crossAbove))
	svc.RuleAdded(newRule(t, "below", below))

	// below: true, false, true -> 2 alerts. cross: 9->11 and 9->12 -> 2 alerts.
	if err := svc.IngestBatch(ticks("EVAL:A", 9, 11, 11, 9, 12)); err != nil {
		t.Fatal(err)
	}
	count := map[string]int{}
	for _, a := range alertsOf(t, db) {
		count[a.RuleID]++
		if a.TriggeredAt.After(a.DetectedAt) {
			t.Errorf("triggered_at %s after detected_at %s", a.TriggeredAt, a.DetectedAt)
		}
	}
	want := map[string]int{"true": 1, "cross": 2, "below": 2}
	for id, n := range want {
		if count[id] != n {
			t.Errorf("rule %s fired %d times, want %d", id, count[id], n)
		}
	}
}

func TestCrossingNeedsPreviousTick(t *testing.T) {
	db := openDB(t, filepath.Join(t.TempDir(), "db"))
	svc := NewService(db, newAlerts(t, db))
	svc.RuleAdded(newRule(t, "cross", `{"symbols":["EVAL:A"],"condition":{"left":{"price":{}},"op":"crosses_above","right":{"value":0}}}`))
	if err := svc.IngestBatch(ticks("EVAL:A", 5, 6)); err != nil {
		t.Fatal(err)
	}
	if n := len(alertsOf(t, db)); n != 0 {
		t.Fatalf("got %d alerts, want none: the first tick is not a crossing", n)
	}
}

func TestOutOfOrderBatchIsRejectedWhole(t *testing.T) {
	db := openDB(t, filepath.Join(t.TempDir(), "db"))
	svc := NewService(db, newAlerts(t, db))
	svc.RuleAdded(newRule(t, "true", alwaysTrue))
	batch := []Tick{
		{Symbol: "EVAL:A", Price: 1, Time: t0.Add(time.Second)},
		{Symbol: "EVAL:A", Price: 1, Time: t0},
	}
	err := svc.IngestBatch(batch)
	if apperr.KindOf(err) != apperr.KindInvalid || !strings.Contains(err.Error(), "ticks[1]") {
		t.Fatalf("error = %v, want invalid naming ticks[1]", err)
	}
	if n := len(alertsOf(t, db)); n != 0 {
		t.Fatalf("got %d alerts from a rejected batch", n)
	}
	// Nothing was applied, so the earlier timestamp is still accepted.
	if err := svc.IngestBatch(batch[1:]); err != nil {
		t.Fatal(err)
	}
}

func TestRestartKeepsStateAndDoesNotRepeat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db")
	db := openDB(t, path)
	svc := NewService(db, newAlerts(t, db))
	rules := []*rule.Rule{newRule(t, "true", alwaysTrue), newRule(t, "cross", crossAbove)}
	for _, r := range rules {
		svc.RuleAdded(r)
	}
	if err := svc.IngestBatch(ticks("EVAL:A", 9, 11)); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil { // no Flush: EVAL ticks are saved with the request
		t.Fatal(err)
	}

	db = openDB(t, path)
	svc = NewService(db, newAlerts(t, db))
	if err := svc.PreloadStates(); err != nil {
		t.Fatal(err)
	}
	for _, r := range rules {
		svc.RuleAdded(r)
	}
	svc.DonePreload()

	stale := Tick{Symbol: "EVAL:A", Price: 12, Time: t0}
	if err := svc.IngestBatch([]Tick{stale}); err == nil {
		t.Fatal("a tick before the last saved one must be rejected after restart")
	}
	next := Tick{Symbol: "EVAL:A", Price: 12, Time: t0.Add(time.Minute)}
	if err := svc.IngestBatch([]Tick{next}); err != nil {
		t.Fatal(err)
	}
	if n := len(alertsOf(t, db)); n != 2 {
		t.Fatalf("got %d alerts, want the 2 from before the restart and no repeats", n)
	}
}

func TestStreamIndicatorOnClosedCandles(t *testing.T) {
	db := openDB(t, filepath.Join(t.TempDir(), "db"))
	svc := NewService(db, newAlerts(t, db))
	svc.RuleAdded(newRule(t, "sma", `{"symbols":["EVAL:A"],"condition":{"left":{"price":{}},"op":"gt",
		"right":{"indicator":{"name":"sma","interval":"1min","time_period":2}}}}`))
	batch := []Tick{
		{Symbol: "EVAL:A", Price: 10, Time: t0},                       // candle 15:00 opens
		{Symbol: "EVAL:A", Price: 12, Time: t0.Add(30 * time.Second)}, // candle 15:00 closes at 12
		{Symbol: "EVAL:A", Price: 8, Time: t0.Add(time.Minute)},       // candle 15:01 opens
		{Symbol: "EVAL:A", Price: 20, Time: t0.Add(2 * time.Minute)},  // 15:01 closes at 8: sma = 10
	}
	if err := svc.IngestBatch(batch); err != nil {
		t.Fatal(err)
	}
	got := alertsOf(t, db)
	if len(got) != 1 || !got[0].TriggeredAt.Equal(batch[3].Time) {
		t.Fatalf("alerts = %+v, want one at the tick after the second candle closed", got)
	}
}

func TestFailedBatchSaveLeavesRuleReadyToFire(t *testing.T) {
	db := openDB(t, filepath.Join(t.TempDir(), "db"))
	svc := NewService(db, newAlerts(t, db))
	svc.RuleAdded(newRule(t, "true", alwaysTrue))
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	if err := svc.IngestBatch(ticks("EVAL:A", 9)); err == nil {
		t.Fatal("want the store error")
	}
	st := svc.lookup("EVAL:A")
	if i := st.rules.byID["true"]; st.rules.hot[i].active {
		t.Fatal("rule is active though its alert was not saved; it would never fire")
	}
}

func TestEvalTicksCannotFreezeARealSymbol(t *testing.T) {
	db := openDB(t, filepath.Join(t.TempDir(), "db"))
	svc := NewService(db, newAlerts(t, db))
	svc.now = func() time.Time { return t0 }
	future := Tick{Symbol: "BTC/USD", Price: 1, Time: t0.Add(24 * time.Hour)}
	if err := svc.IngestBatch([]Tick{future}); err == nil {
		t.Fatal("a real symbol accepted a tick dated a day ahead")
	}
	future.Symbol = "EVAL:A"
	if err := svc.IngestBatch([]Tick{future}); err != nil {
		t.Fatalf("EVAL symbols run on tick time: %v", err)
	}
}
