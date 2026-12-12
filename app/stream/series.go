package stream

import (
	"time"

	"github.com/hegdemanu/hackathon-backend/app/indicator"
	"github.com/hegdemanu/hackathon-backend/app/rule"
	"github.com/hegdemanu/hackathon-backend/internal/twelvedata"
)

// maxHistory bounds the closed candles kept per symbol and interval: enough
// for the longest indicator period to converge to the API's values, and a
// fixed memory cost.
const maxHistory = historyPerPeriod * indicator.MaxPeriod

// historyPerPeriod is how many periods of history an indicator is warmed up
// with: recursive ones (ema, rsi) then carry under 0.1% of their seed.
const historyPerPeriod = 5

// seriesSet builds candles from ticks for every interval the symbol's rules
// use, and keeps their indicators up to date on each closed candle.
type seriesSet struct {
	byInterval map[string]*series
}

// candle is a candle's start and its close (for the open one: latest price).
type candle struct {
	Start time.Time `json:"t"`
	Close float64   `json:"c"`
}

type series struct {
	interval rule.Interval
	open     candle
	hasOpen  bool
	history  []candle // closed candles, oldest first, at most maxHistory
	calcs    map[string]*calc

	// Warm-up bookkeeping, see takeStale, warm and markGap.
	stale    bool      // history may miss candles the API has
	warming  bool      // a warm-up request is in flight
	warmedTo time.Time // the API was last asked for every candle before this
}

type calc struct {
	ind  rule.Indicator
	impl indicator.Calculator
}

func newCalc(ind rule.Indicator, history []candle) *calc {
	impl := indicator.New(indicator.Name(ind.Name), indicator.Spec{Output: ind.Output, Params: ind.Params})
	for _, c := range history {
		impl.Update(c.Close)
	}
	return &calc{ind: ind, impl: impl}
}

func newSeriesSet() *seriesSet { return &seriesSet{byInterval: map[string]*series{}} }

// require adds candles and indicators for the rule's intraday indicators. A
// new series is stale until it is warmed up.
func (ss *seriesSet) require(r *rule.Rule) {
	r.Condition.Operands(func(op rule.Operand) {
		ind, ok := op.(rule.Indicator)
		if !ok || ind.Interval.Daily {
			return
		}
		s := ss.byInterval[ind.Interval.Name]
		if s == nil {
			s = &series{interval: ind.Interval, calcs: map[string]*calc{}, stale: true}
			ss.byInterval[ind.Interval.Name] = s
		}
		if s.calcs[ind.Key()] == nil {
			s.calcs[ind.Key()] = newCalc(ind, s.history)
		}
	})
}

// takeStale returns the intervals that need a warm-up and marks them as
// warming, so each has at most one request in flight.
func (ss *seriesSet) takeStale() []string {
	var out []string
	for name, s := range ss.byInterval {
		if s.stale && !s.warming {
			s.stale, s.warming = false, true
			out = append(out, name)
		}
	}
	return out
}

// claim marks an interval as warming for a retry, unless another warm-up
// is already in flight.
func (ss *seriesSet) claim(interval string) bool {
	s := ss.byInterval[interval]
	if s == nil || s.warming {
		return false
	}
	s.stale, s.warming = false, true
	return true
}

// warmFailed ends a warm-up that got no candles; a later gap asks again.
func (ss *seriesSet) warmFailed(interval string) {
	if s := ss.byInterval[interval]; s != nil {
		s.warming = false
	}
}

// warm merges closed candles from the API into the interval's history, so
// indicators match the API at once instead of after hundreds of live
// candles. The API is the source of truth for every candle it returns;
// candles closed locally after its newest one are kept. It reports whether
// the history now reaches the open candle with nothing missing at the end:
// false when the API has not published the last closed candle yet.
func (ss *seriesSet) warm(interval string, bars []twelvedata.Bar, now time.Time) bool {
	s := ss.byInterval[interval]
	if s == nil {
		return true
	}
	s.warming = false
	boundary := now.UTC().Truncate(s.interval.Duration)
	if s.hasOpen {
		boundary = s.open.Start
	}
	merged := make([]candle, 0, maxHistory)
	for _, b := range bars {
		if b.Start.Before(boundary) { // the API's newest candle may still be open
			merged = append(merged, candle{Start: b.Start, Close: b.Close})
		}
	}
	var newestAPI time.Time
	if n := len(merged); n > 0 {
		newestAPI = merged[n-1].Start
	}
	for _, c := range s.history {
		if c.Start.After(newestAPI) {
			merged = append(merged, c)
		}
	}
	s.history = merged
	s.trim()
	s.warmedTo = boundary
	for key, c := range s.calcs {
		s.calcs[key] = newCalc(c.ind, s.history)
	}
	n := len(s.history)
	return n > 0 && !s.history[n-1].Start.Add(s.interval.Duration).Before(boundary)
}

// valueSink receives indicator values by operand key.
type valueSink interface {
	setValue(key string, v float64)
}

// update feeds a tick and writes indicator values into snap.
func (ss *seriesSet) update(t Tick, snap valueSink) {
	for _, s := range ss.byInterval {
		start := t.candleTime().UTC().Truncate(s.interval.Duration)
		switch {
		case !s.hasOpen:
			s.markGap(start)
			s.open, s.hasOpen = candle{Start: start, Close: t.Price}, true
		case start.After(s.open.Start):
			// The first tick of the next interval closes the open candle.
			s.close(s.open)
			s.markGap(start)
			s.open = candle{Start: start, Close: t.Price}
		default:
			s.open.Close = t.Price
		}
		s.values(snap)
	}
}

// values writes the indicators' current values into snap.
func (ss *seriesSet) values(snap valueSink) {
	for _, s := range ss.byInterval {
		s.values(snap)
	}
}

func (s *series) values(snap valueSink) {
	for key, c := range s.calcs {
		if v, ok := c.impl.Value(); ok {
			snap.setValue(key, v)
		}
	}
}

// correct sets the close of the closed candle that ends with minute to
// price and recomputes the indicators. A series whose candle for minute is
// still open, or ends after minute, is left alone: its close is a later
// price. It reports whether any candle changed.
func (ss *seriesSet) correct(minute time.Time, price float64) bool {
	changed := false
	for _, s := range ss.byInterval {
		start := minute.UTC().Truncate(s.interval.Duration)
		endsWithMinute := start.Add(s.interval.Duration).Equal(minute.Add(time.Minute))
		if !s.hasOpen || !start.Before(s.open.Start) || !endsWithMinute {
			continue
		}
		for i := len(s.history) - 1; i >= 0 && !s.history[i].Start.Before(start); i-- {
			if s.history[i].Start.Equal(start) {
				s.history[i].Close = price
				for key, c := range s.calcs {
					s.calcs[key] = newCalc(c.ind, s.history)
				}
				changed = true
				break
			}
		}
	}
	return changed
}

// markGap marks the series stale when candles are missing between the last
// closed one and the one opening at start, and the API may have them because
// they are not older than what it was last asked for. So a gap the API has
// too, such as a quiet minute, costs one request, not one per tick.
func (s *series) markGap(start time.Time) {
	n := len(s.history)
	if n == 0 {
		return
	}
	missingFrom := s.history[n-1].Start.Add(s.interval.Duration)
	if missingFrom.Before(start) && !missingFrom.Before(s.warmedTo) {
		s.stale = true
	}
}

func (s *series) close(c candle) {
	s.history = append(s.history, c)
	s.trim()
	for _, calc := range s.calcs {
		calc.impl.Update(c.Close)
	}
}

func (s *series) trim() {
	if n := len(s.history); n > maxHistory {
		s.history = append(s.history[:0], s.history[n-maxHistory:]...)
	}
}

type savedSeries struct {
	Intervals map[string]savedInterval `json:"intervals"`
}

type savedInterval struct {
	Open    candle   `json:"open"`
	HasOpen bool     `json:"has_open"`
	Candles []candle `json:"candles"`
}

// save returns the state to persist. Closed candles are kept only when asked:
// a live symbol fetches them from the API again after a restart, which also
// covers the downtime, so its state stays small enough to save every second.
func (ss *seriesSet) save(withHistory bool) *savedSeries {
	if len(ss.byInterval) == 0 {
		return nil
	}
	out := &savedSeries{Intervals: map[string]savedInterval{}}
	for name, s := range ss.byInterval {
		si := savedInterval{Open: s.open, HasOpen: s.hasOpen}
		if withHistory {
			si.Candles = s.history
		}
		out.Intervals[name] = si
	}
	return out
}

// restore loads saved candles; indicators are rebuilt from the history when
// rules require them. A restored series is stale, so a live symbol fetches
// the candles that closed while the engine was down.
func (ss *seriesSet) restore(saved *savedSeries) {
	if saved == nil {
		return
	}
	for name, si := range saved.Intervals {
		iv, ok := rule.Intervals[name]
		if !ok {
			continue
		}
		ss.byInterval[name] = &series{
			interval: iv, open: si.Open, hasOpen: si.HasOpen,
			history: si.Candles, calcs: map[string]*calc{}, stale: true,
		}
	}
}
