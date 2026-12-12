package stream

import (
	"time"

	"github.com/hegdemanu/hackathon-backend/app/indicator"
	"github.com/hegdemanu/hackathon-backend/app/rule"
	"github.com/hegdemanu/hackathon-backend/internal/twelvedata"
)

// maxHistory bounds the closed candles kept per symbol and interval: enough
// to warm up any indicator a rule may add later, and a fixed memory cost.
const maxHistory = 500

// seriesSet builds candles from ticks for every interval the symbol's rules
// use, and keeps their indicators up to date on each closed candle.
type seriesSet struct {
	byInterval map[string]*series
}

type series struct {
	interval  rule.Interval
	openStart time.Time
	openClose float64
	hasOpen   bool
	history   []float64 // closes of closed candles, oldest first
	calcs     map[string]*calc
}

type calc struct {
	ind  rule.Indicator
	impl indicator.Calculator
}

func newCalc(ind rule.Indicator, history []float64) *calc {
	impl := indicator.New(indicator.Name(ind.Name), indicator.Spec{Output: ind.Output, Param: ind.IntParam})
	for _, c := range history {
		impl.Update(c)
	}
	return &calc{ind: ind, impl: impl}
}

func newSeriesSet() *seriesSet { return &seriesSet{byInterval: map[string]*series{}} }

// require adds candles and indicators for the rule's intraday indicators and
// returns the intervals that have no history yet.
func (ss *seriesSet) require(r *rule.Rule) []string {
	var cold []string
	r.Condition.Operands(func(op rule.Operand) {
		ind, ok := op.(rule.Indicator)
		if !ok || ind.Interval.Daily {
			return
		}
		s := ss.byInterval[ind.Interval.Name]
		if s == nil {
			s = &series{interval: ind.Interval, calcs: map[string]*calc{}}
			ss.byInterval[ind.Interval.Name] = s
			cold = append(cold, ind.Interval.Name)
		}
		if s.calcs[ind.Key()] == nil {
			s.calcs[ind.Key()] = newCalc(ind, s.history)
		}
	})
	return cold
}

// warm seeds an interval's history with closed candles from the API, so
// indicators are ready at once instead of after hundreds of live candles.
// Candles closed locally while the request was in flight are kept.
func (ss *seriesSet) warm(interval string, bars []twelvedata.Bar, now time.Time) {
	s := ss.byInterval[interval]
	if s == nil {
		return
	}
	// Live candles cover the last len(history) intervals before the open one.
	cutoff := now.UTC().Truncate(s.interval.Duration)
	if s.hasOpen {
		cutoff = s.openStart
	}
	cutoff = cutoff.Add(-time.Duration(len(s.history)) * s.interval.Duration)
	seeded := make([]float64, 0, maxHistory)
	for _, b := range bars {
		if b.Start.Before(cutoff) {
			seeded = append(seeded, b.Close)
		}
	}
	s.history = append(seeded, s.history...)
	s.trim()
	for key, c := range s.calcs {
		s.calcs[key] = newCalc(c.ind, s.history)
	}
}

// update feeds a tick and writes indicator values into snap.
func (ss *seriesSet) update(t Tick, snap rule.MapSnapshot) {
	for _, s := range ss.byInterval {
		start := t.Time.UTC().Truncate(s.interval.Duration)
		switch {
		case !s.hasOpen:
			s.openStart, s.openClose, s.hasOpen = start, t.Price, true
		case start.After(s.openStart):
			// The first tick of the next interval closes the open candle.
			s.close(s.openClose)
			s.openStart, s.openClose = start, t.Price
		default:
			s.openClose = t.Price
		}
		for key, c := range s.calcs {
			if v, ok := c.impl.Value(); ok {
				snap[key] = v
			}
		}
	}
}

func (s *series) close(price float64) {
	s.history = append(s.history, price)
	s.trim()
	for _, c := range s.calcs {
		c.impl.Update(price)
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
	OpenStart time.Time `json:"open_start"`
	OpenClose float64   `json:"open_close"`
	HasOpen   bool      `json:"has_open"`
	History   []float64 `json:"history"`
}

func (ss *seriesSet) save() *savedSeries {
	if len(ss.byInterval) == 0 {
		return nil
	}
	out := &savedSeries{Intervals: map[string]savedInterval{}}
	for name, s := range ss.byInterval {
		out.Intervals[name] = savedInterval{s.openStart, s.openClose, s.hasOpen, s.history}
	}
	return out
}

// restore loads saved candles; indicators are rebuilt from the history when
// rules require them.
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
			interval: iv, openStart: si.OpenStart, openClose: si.OpenClose, hasOpen: si.HasOpen,
			history: si.History, calcs: map[string]*calc{},
		}
	}
}
