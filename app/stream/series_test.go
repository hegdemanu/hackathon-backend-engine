package stream

import (
	"context"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/hegdemanu/hackathon-backend/app/rule"
	"github.com/hegdemanu/hackathon-backend/internal/twelvedata"
)

const (
	liveSMA2 = `{"symbols":["EUR/USD"],"condition":{"left":{"price":{}},"op":"gt",
		"right":{"indicator":{"name":"sma","interval":"1min","time_period":2}}}}`
	smaKey = "indicator:sma:1min:time_period=2"
)

// minuteBars returns one-minute bars starting at start with the given closes.
func minuteBars(start time.Time, closes ...float64) []twelvedata.Bar {
	out := make([]twelvedata.Bar, len(closes))
	for i, c := range closes {
		out[i] = twelvedata.Bar{Start: start.Add(time.Duration(i) * time.Minute), Close: c}
	}
	return out
}

func closesOf(s *series) []float64 {
	out := make([]float64, len(s.history))
	for i, c := range s.history {
		out[i] = c.Close
	}
	return out
}

func newSMASeries(t *testing.T) (*seriesSet, *series) {
	t.Helper()
	ss := newSeriesSet()
	ss.require(newRule(t, "r", liveSMA2))
	return ss, ss.byInterval[rule.Interval1Min]
}

func TestWarmKeepsLocalCandlesAfterTheAPIs(t *testing.T) {
	ss, s := newSMASeries(t)
	snap := mapSink{}
	// Live candles 15:03 and 15:04 close; 15:05 is open.
	for i, p := range []float64{30, 40, 50} {
		ss.update(Tick{Symbol: "EUR/USD", Price: p, Time: t0.Add(time.Duration(3+i) * time.Minute)}, snap)
	}
	// The API has 15:00 to 15:03 and the open 15:05 candle, but not 15:04 yet.
	bars := append(minuteBars(t0, 1, 2, 3, 31), minuteBars(t0.Add(5*time.Minute), 99)...)
	if !ss.warm(rule.Interval1Min, bars, t0.Add(5*time.Minute)) {
		t.Fatal("warm reported a missing candle, but the local 15:04 candle fills it")
	}
	if got, want := closesOf(s), []float64{1, 2, 3, 31, 40}; !slices.Equal(got, want) {
		t.Fatalf("history = %v, want the API's closes then the local 15:04 close: %v", got, want)
	}
	if v, _ := s.calcs[smaKey].impl.Value(); v != (31+40)/2.0 {
		t.Fatalf("sma = %v, want it rebuilt from the merged history", v)
	}
}

func TestWarmReportsTheMissingLastCandle(t *testing.T) {
	ss, _ := newSMASeries(t)
	now := t0.Add(5*time.Minute + 2*time.Second)
	if ss.warm(rule.Interval1Min, minuteBars(t0, 1, 2, 3, 4), now) {
		t.Fatal("15:04 is closed but missing, warm must ask again")
	}
	if !ss.warm(rule.Interval1Min, minuteBars(t0, 1, 2, 3, 4, 5, 6), now) {
		t.Fatal("15:00 to 15:04 are all there and 15:05 is open, warm is complete")
	}
}

func TestGapAsksTheAPIOnce(t *testing.T) {
	ss, _ := newSMASeries(t)
	if got := ss.takeStale(); !slices.Equal(got, []string{rule.Interval1Min}) {
		t.Fatalf("a new series must warm up, got %v", got)
	}
	if got := ss.takeStale(); len(got) != 0 {
		t.Fatalf("a warm-up is in flight, got %v", got)
	}
	ss.warm(rule.Interval1Min, minuteBars(t0, 1, 2), t0.Add(2*time.Minute))
	snap := mapSink{}
	// The 15:02 candle is open; the next tick comes at 15:05.
	ss.update(Tick{Symbol: "EUR/USD", Price: 3, Time: t0.Add(2 * time.Minute)}, snap)
	ss.update(Tick{Symbol: "EUR/USD", Price: 6, Time: t0.Add(5 * time.Minute)}, snap)
	if got := ss.takeStale(); !slices.Equal(got, []string{rule.Interval1Min}) {
		t.Fatalf("15:03 and 15:04 are missing, want a warm-up, got %v", got)
	}
	// The API has no candles there either: a quiet market.
	ss.warm(rule.Interval1Min, minuteBars(t0, 1, 2, 3), t0.Add(5*time.Minute))
	ss.update(Tick{Symbol: "EUR/USD", Price: 7, Time: t0.Add(6 * time.Minute)}, snap)
	if got := ss.takeStale(); len(got) != 0 {
		t.Fatalf("the gap was already asked for, got %v", got)
	}
}

func TestLiveHistoryIsNotSavedAndRestoresStale(t *testing.T) {
	ss, _ := newSMASeries(t)
	ss.warm(rule.Interval1Min, minuteBars(t0, 1, 2, 3), t0.Add(3*time.Minute))
	if c := ss.save(false).Intervals[rule.Interval1Min].Candles; c != nil {
		t.Fatalf("live candles saved: %v", c)
	}
	saved := ss.save(true)
	restored := newSeriesSet()
	restored.restore(saved)
	restored.require(newRule(t, "r", liveSMA2))
	if got := restored.takeStale(); !slices.Equal(got, []string{rule.Interval1Min}) {
		t.Fatalf("a restored series must warm up again, got %v", got)
	}
	if got := closesOf(restored.byInterval[rule.Interval1Min]); !slices.Equal(got, []float64{1, 2, 3}) {
		t.Fatalf("restored history = %v", got)
	}
}

// fakeHistory serves fixed bars and records the requests.
type fakeHistory struct {
	mu    sync.Mutex
	bars  []twelvedata.Bar
	calls int
}

func (f *fakeHistory) Bars(context.Context, string, string, int) ([]twelvedata.Bar, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return f.bars, nil
}

func TestLiveIndicatorWarmsUpFromHistory(t *testing.T) {
	db := openDB(t, filepath.Join(t.TempDir(), "db"))
	svc := NewService(db, newAlerts(t, db))
	now := t0.Add(3*time.Minute + time.Second)
	svc.now = func() time.Time { return now }
	src := &fakeHistory{bars: minuteBars(t0, 10, 12, 14, 99)} // 15:03 is still open
	svc.UseHistory(context.Background(), src)
	svc.RuleAdded(newRule(t, "r", liveSMA2))

	st := svc.lookup("EUR/USD")
	deadline := time.Now().Add(5 * time.Second)
	for {
		st.mu.Lock()
		s := st.series.byInterval[rule.Interval1Min]
		v, ready := s.calcs[smaKey].impl.Value()
		warming := s.warming
		st.mu.Unlock()
		if ready && !warming {
			if v != 13 {
				t.Fatalf("sma = %v, want 13 from the closed API candles 12 and 14", v)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("indicator never warmed up")
		}
		time.Sleep(time.Millisecond)
	}
	ctx, cancel := context.WithCancel(context.Background())
	svc.Start(ctx, 1, time.Hour)
	t.Cleanup(func() { cancel(); svc.Wait() })
	svc.Ingest(Tick{Symbol: "EUR/USD", Price: 20, Time: now})
	if err := svc.Sync(); err != nil {
		t.Fatal(err)
	}
	if got := alertsOf(t, db); len(got) != 1 || got[0].Values[smaKey] != 13 {
		t.Fatalf("alerts = %+v, want one with sma 13", got)
	}
	src.mu.Lock()
	defer src.mu.Unlock()
	if src.calls != 1 {
		t.Fatalf("history called %d times, want once", src.calls)
	}
}

// mapSink collects indicator values by key.
type mapSink rule.MapSnapshot

func (m mapSink) setValue(key string, v float64) { m[key] = v }
