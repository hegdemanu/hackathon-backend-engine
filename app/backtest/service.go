// Package backtest replays a rule over past daily candles with the same
// evaluator the stream uses.
package backtest

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/hegdemanu/hackathon-backend/app/rule"
	"github.com/hegdemanu/hackathon-backend/internal/apperr"
	"github.com/hegdemanu/hackathon-backend/internal/twelvedata"
)

// MaxDays bounds a backtest window.
const MaxDays = 1000

// marketClose is when a stock's daily candle is treated as closed, in the
// exchange's time zone. Guess: 16:00 for US exchanges.
const marketClose = 16

// Source is the daily market data a backtest needs.
type Source interface {
	TimeSeries(ctx context.Context, symbol, interval string, size int) (*twelvedata.Series, error)
	Indicator(ctx context.Context, name, symbol, interval, output string, params map[string]string, size int) (map[string]float64, error)
	Fundamentals(ctx context.Context, endpoint, symbol string) (any, error)
}

// Alert is what a rule would have fired on one daily candle.
type Alert struct {
	Symbol      string             `json:"symbol"`
	TriggeredAt string             `json:"triggered_at"`
	Values      map[string]float64 `json:"values"`
}

// Service runs backtests.
type Service struct {
	src Source
	now func() time.Time
}

// NewService returns a backtest service.
func NewService(src Source) *Service { return &Service{src: src, now: time.Now} }

// Run evaluates r on each of the last days closed daily candles of each symbol.
func (s *Service) Run(ctx context.Context, r *rule.Rule, days int) ([]Alert, error) {
	if days < 1 || days > MaxDays {
		return nil, apperr.Invalid("days must be between 1 and %d", MaxDays)
	}
	if r.Intraday() {
		return nil, apperr.Invalid("backtest runs on daily candles; this rule uses intraday indicators")
	}
	results := make([][]Alert, len(r.Symbols))
	errs := make([]error, len(r.Symbols))
	var wg sync.WaitGroup
	for i, sym := range r.Symbols {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], errs[i] = s.runSymbol(ctx, r, sym, days)
		}()
	}
	wg.Wait()
	out := []Alert{}
	for i, err := range errs {
		if err != nil {
			return nil, err
		}
		out = append(out, results[i]...)
	}
	return out, nil
}

func (s *Service) runSymbol(ctx context.Context, r *rule.Rule, sym string, days int) ([]Alert, error) {
	// Two extra candles: the previous day for crossings and the day before it
	// for the state the window starts in, plus one in case today's is open.
	size := days + 3
	series, err := s.src.TimeSeries(ctx, sym, "1day", size)
	if err != nil {
		return nil, upstream(sym, err)
	}
	candles := s.closed(series)
	if len(candles) == 0 {
		return nil, nil
	}
	snaps := make([]rule.MapSnapshot, len(candles))
	for i, c := range candles {
		snaps[i] = rule.MapSnapshot{rule.PriceKey: c.Close}
	}
	if err := s.fill(ctx, r, sym, candles, snaps, size); err != nil {
		return nil, err
	}

	start := max(len(candles)-days, 0)
	// The state before the window: was the condition already true?
	active := false
	if start > 0 {
		var prev rule.Snapshot
		if start > 1 {
			prev = snaps[start-2]
		}
		active = r.Condition.Evaluate(snaps[start-1], prev, nil)
	}
	var out []Alert
	for i := start; i < len(candles); i++ {
		var prev rule.Snapshot
		if i > 0 {
			prev = snaps[i-1]
		}
		values := map[string]float64{}
		ok := r.Condition.Evaluate(snaps[i], prev, values)
		if ok && !active {
			out = append(out, Alert{Symbol: sym, TriggeredAt: candles[i].Date, Values: values})
		}
		active = ok
	}
	return out, nil
}

// fill adds indicator and field values to each day's snapshot.
func (s *Service) fill(ctx context.Context, r *rule.Rule, sym string, candles []twelvedata.Candle, snaps []rule.MapSnapshot, size int) error {
	done := map[string]bool{}
	var err error
	r.Condition.Operands(func(op rule.Operand) {
		if err != nil || done[op.Key()] {
			return
		}
		done[op.Key()] = true
		switch o := op.(type) {
		case rule.Indicator:
			var vals map[string]float64
			vals, err = s.src.Indicator(ctx, o.Name, sym, o.Interval.Name, o.Output, o.Params, size)
			if err != nil {
				err = upstream(sym, err)
				return
			}
			for i, c := range candles {
				if v, ok := vals[c.Date]; ok {
					snaps[i][o.Key()] = v
				}
			}
		case rule.Field:
			var doc any
			doc, err = s.src.Fundamentals(ctx, o.Endpoint, sym)
			if err != nil {
				err = upstream(sym, err)
				return
			}
			// A field is the current value: the same on every day.
			if v, ok := Lookup(doc, o.Path); ok {
				for i := range snaps {
					snaps[i][o.Key()] = v
				}
			}
		}
	})
	return err
}

// closed drops today's candle while it is still open.
func (s *Service) closed(series *twelvedata.Series) []twelvedata.Candle {
	c := series.Candles
	if len(c) == 0 {
		return c
	}
	loc := time.UTC
	if series.Timezone != "" {
		if l, err := time.LoadLocation(series.Timezone); err == nil {
			loc = l
		}
	}
	now := s.now().In(loc)
	today := now.Format("2006-01-02")
	last := c[len(c)-1].Date
	if len(last) > 10 {
		last = last[:10]
	}
	// Crypto and forex trade around the clock: today's candle is open until
	// midnight UTC. Exchange-listed instruments close at the end of the session.
	open := last >= today && (series.Timezone == "" || now.Hour() < marketClose)
	if open {
		return c[:len(c)-1]
	}
	return c
}

// Lookup walks a decoded JSON document along path; numeric segments index
// arrays. It returns false when the path does not exist or is not a number.
func Lookup(doc any, path []string) (float64, bool) {
	cur := doc
	for _, p := range path {
		switch node := cur.(type) {
		case map[string]any:
			v, ok := node[p]
			if !ok {
				return 0, false
			}
			cur = v
		case []any:
			i, err := strconv.Atoi(p)
			if err != nil || i < 0 || i >= len(node) {
				return 0, false
			}
			cur = node[i]
		default:
			return 0, false
		}
	}
	switch v := cur.(type) {
	case float64:
		return v, true
	case string:
		f, err := strconv.ParseFloat(v, 64)
		return f, err == nil
	}
	return 0, false
}

func upstream(sym string, err error) error {
	var apiErr *twelvedata.APIError
	if errors.As(err, &apiErr) && apiErr.Code == 400 {
		return apperr.Invalid("%s: %s", sym, apiErr.Message)
	}
	if errors.As(err, &apiErr) && apiErr.Code == 404 {
		return apperr.Invalid("%s: symbol or indicator not found: %s", sym, apiErr.Message)
	}
	return apperr.Upstream("%s: market data unavailable: %v", sym, fmt.Sprint(err))
}
