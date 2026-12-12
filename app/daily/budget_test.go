package daily

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hegdemanu/hackathon-backend/app/alert"
	"github.com/hegdemanu/hackathon-backend/app/rule"
	"github.com/hegdemanu/hackathon-backend/internal/clock"
	"github.com/hegdemanu/hackathon-backend/internal/store"
	"github.com/hegdemanu/hackathon-backend/internal/twelvedata"
	bolt "go.etcd.io/bbolt"
)

// The Level 7 load: hundreds of users with daily rules over thousands of
// instruments, against a fake Twelve Data that enforces the real credit rule.
const (
	loadUsers        = 300
	loadRulesPerUser = 10
	loadSymbols      = 2000
	loadSeed         = 7
	loadConcurrency  = 16
	apiCredits       = 610
	interactiveKeep  = 110
	fakeAPIKey       = "test-key"
	// alertsPageSize is larger than any one user's alerts.
	alertsPageSize = 1000
)

// Operands a load rule compares with zero; every one is positive in the fake
// data, so each rule fires once on its first candle.
var loadOperands = []struct {
	json  string
	daily bool // refetched after each candle close; fundamentals are not
}{
	{`{"indicator":{"name":"rsi","interval":"1day","time_period":14}}`, true},
	{`{"indicator":{"name":"sma","interval":"1day","time_period":50}}`, true},
	{`{"indicator":{"name":"ema","interval":"1day","time_period":20}}`, true},
	{`{"field":"statistics.valuations_metrics.trailing_pe"}`, false},
}

// Twelve Data endpoints the fake serves.
const (
	pathTimeSeries = "/time_series"
	pathStatistics = "/statistics"
	fakeClose      = "101.25"
	fakeIndicator  = "55.5"
	fakeTrailingPE = 24.5
)

// budgetAPI is a fake Twelve Data: daily candles up to yesterday, constant
// indicator values, and fundamentals. Like the real API it answers 429 once
// a wall-clock minute has used its credits.
type budgetAPI struct {
	clk *clock.Fake

	mu       sync.Mutex
	perMin   map[time.Time]int
	calls    map[string]int // by endpoint, symbol and params
	rejected int
}

func newBudgetAPI(clk *clock.Fake) *budgetAPI {
	return &budgetAPI{clk: clk, perMin: map[time.Time]int{}, calls: map[string]int{}}
}

func (a *budgetAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	q.Del("apikey")
	now := a.clk.Now()
	a.mu.Lock()
	minute := now.Truncate(time.Minute)
	a.perMin[minute]++
	over := a.perMin[minute] > apiCredits
	if over {
		a.rejected++
	} else {
		a.calls[r.URL.Path+"?"+q.Encode()]++
	}
	a.mu.Unlock()
	if over {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"code":429,"message":"out of credits","status":"error"}`))
		return
	}
	size, _ := strconv.Atoi(q.Get("outputsize"))
	switch r.URL.Path {
	case pathTimeSeries:
		writeJSON(w, map[string]any{"meta": map[string]string{"symbol": q.Get("symbol")}, "values": dailyRows(now, size, "close", fakeClose), "status": "ok"})
	case pathStatistics:
		writeJSON(w, map[string]any{"statistics": map[string]any{"valuations_metrics": map[string]float64{"trailing_pe": fakeTrailingPE}}})
	default: // an indicator, named by the path
		writeJSON(w, map[string]any{"values": dailyRows(now, size, strings.TrimPrefix(r.URL.Path, "/"), fakeIndicator), "status": "ok"})
	}
}

// dailyRows returns size daily rows ending yesterday, newest first.
func dailyRows(now time.Time, size int, field, value string) []map[string]string {
	rows := make([]map[string]string, size)
	for i := range rows {
		rows[i] = map[string]string{"datetime": now.AddDate(0, 0, -1-i).Format(dateLayout), field: value}
	}
	return rows
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// snapshot returns the calls so far and the busiest minute.
func (a *budgetAPI) snapshot() (calls map[string]int, busiest int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	calls = make(map[string]int, len(a.calls))
	for k, v := range a.calls {
		calls[k] = v
	}
	for _, n := range a.perMin {
		busiest = max(busiest, n)
	}
	return calls, busiest
}

// loadPlan is the generated load and the API calls it should cost.
type loadPlan struct {
	rules []*rule.Rule
	// fetches is one per symbol (its candles) plus one per distinct
	// (symbol, operand): what the first pass costs when calls are shared.
	fetches int
	// dailyFetches is the part of fetches that goes stale at a candle close.
	dailyFetches int
}

func newLoadPlan(t *testing.T) loadPlan {
	t.Helper()
	rng := rand.New(rand.NewPCG(loadSeed, loadSeed))
	type need struct {
		symbol  string
		operand int
	}
	symbols, needs := map[string]bool{}, map[need]bool{}
	var plan loadPlan
	for u := range loadUsers {
		for i := range loadRulesPerUser {
			sym := fmt.Sprintf("SYM%04d", rng.IntN(loadSymbols))
			op := rng.IntN(len(loadOperands))
			body := fmt.Sprintf(`{"name":"load","symbols":[%q],"condition":{"all":[
				{"left":{"price":{}},"op":"gt","right":{"value":0}},
				{"left":%s,"op":"gt","right":{"value":0}}]}}`, sym, loadOperands[op].json)
			r, err := rule.Parse(fmt.Sprintf("user%d", u), bytes.NewReader([]byte(body)))
			if err != nil {
				t.Fatal(err)
			}
			r.ID = fmt.Sprintf("u%d-r%d", u, i)
			plan.rules = append(plan.rules, r)
			symbols[sym] = true
			needs[need{sym, op}] = true
		}
	}
	plan.fetches = len(symbols) + len(needs)
	plan.dailyFetches = len(symbols)
	for n := range needs {
		if loadOperands[n.operand].daily {
			plan.dailyFetches++
		}
	}
	return plan
}

// TestDailyLoadStaysWithinCredits runs the daily worker for 300 users with
// 3,000 rules on 2,000 symbols against a fake Twelve Data and checks that no
// minute goes over the budget, every fetch is shared by all rules that need
// it, and daily data is refetched only after a candle close.
func TestDailyLoadStaysWithinCredits(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC))
	api := newBudgetAPI(clk)
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	limiter, err := twelvedata.NewLimiter(apiCredits, interactiveKeep, clk)
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(t.TempDir(), "db"), alert.Bucket, StateBucket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	loader := NewLoader(twelvedata.NewClient(srv.URL, fakeAPIKey, limiter, clk))
	loader.now = clk.Now
	w := NewWorker(loader, NewRepository(db, newAlerts(t, db)), time.Hour, loadConcurrency)
	w.now = clk.Now

	plan := newLoadPlan(t)
	for _, r := range plan.rules {
		w.RuleAdded(r)
	}
	ctx := twelvedata.WithPriority(context.Background(), twelvedata.Background)
	started := clk.Now()
	w.checkAll(ctx)

	calls, busiest := api.snapshot()
	if api.rejected > 0 || busiest > apiCredits {
		t.Fatalf("busiest minute had %d calls and %d were refused; budget is %d", busiest, api.rejected, apiCredits)
	}
	if total := sum(calls); total != plan.fetches {
		t.Fatalf("first pass made %d calls, want %d: one per symbol and distinct operand", total, plan.fetches)
	}
	for key, n := range calls {
		if n > 1 {
			t.Fatalf("%s fetched %d times, want once for every rule", key, n)
		}
	}
	// Background work leaves the interactive reserve: the pass is spread
	// over at least fetches/(budget-reserve) minutes.
	minMinutes := time.Duration(plan.fetches/(apiCredits-interactiveKeep)) * time.Minute
	if took := clk.Now().Sub(started); took < minMinutes {
		t.Fatalf("pass took %s of API time, want at least %s at %d background credits a minute", took, minMinutes, apiCredits-interactiveKeep)
	}
	assertAlerts(t, db, len(plan.rules))

	clk.Set(clk.Now().Add(time.Hour)) // the next hourly pass, same candle
	w.checkAll(ctx)
	if again, _ := api.snapshot(); sum(again) != plan.fetches {
		t.Fatalf("a pass before the next close made %d calls, want 0", sum(again)-plan.fetches)
	}

	clk.Set(time.Date(2026, 12, 13, 0, 20, 0, 0, time.UTC)) // after the midnight close
	w.checkAll(ctx)
	after, busiest := api.snapshot()
	if refetched := sum(after) - plan.fetches; refetched != plan.dailyFetches {
		t.Fatalf("after the close made %d calls, want %d: daily data only, fundamentals are still fresh", refetched, plan.dailyFetches)
	}
	if api.rejected > 0 || busiest > apiCredits {
		t.Fatalf("busiest minute had %d calls and %d were refused; budget is %d", busiest, api.rejected, apiCredits)
	}
	assertAlerts(t, db, len(plan.rules)) // still true: no repeat
}

func sum(calls map[string]int) int {
	n := 0
	for _, v := range calls {
		n += v
	}
	return n
}

// assertAlerts checks that every rule fired exactly once.
func assertAlerts(t *testing.T, db *bolt.DB, want int) {
	t.Helper()
	repo := newAlerts(t, db)
	got := 0
	for u := range loadUsers {
		alerts, err := repo.Since(fmt.Sprintf("user%d", u), time.Time{}, alertsPageSize)
		if err != nil {
			t.Fatal(err)
		}
		got += len(alerts)
	}
	if got != want {
		t.Fatalf("got %d alerts, want %d: one per rule", got, want)
	}
}
