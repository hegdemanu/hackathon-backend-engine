// Package daily evaluates rules on daily candles: backtests over a past
// window, and a worker that checks each new closed candle and records alerts.
// Both use the evaluator the stream uses.
package daily

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/hegdemanu/hackathon-backend/app/rule"
	"github.com/hegdemanu/hackathon-backend/internal/apperr"
	"github.com/hegdemanu/hackathon-backend/internal/twelvedata"
)

const (
	// marketCloseHour is when a stock's daily candle is treated as closed,
	// in the exchange's time zone. Assumption: US exchanges close at 16:00.
	marketCloseHour = 16
	// extraCandles are fetched beyond the window: the day before it, whose
	// state the window starts in, the day before that for that day's
	// crossings, and one in case today's candle is still open.
	extraCandles = 3
	dateLayout   = "2006-01-02"
	// DefaultBacktestDays is the window of a backtest that names none.
	DefaultBacktestDays = 30
	// sharedHistory is the fewest candles any load asks for. Live checks
	// need only a few, but asking for a default backtest's worth means the
	// worker and backtests hit the same cache entries: one credit serves both.
	sharedHistory = DefaultBacktestDays + extraCandles
)

// Source is the daily market data the package needs.
type Source interface {
	TimeSeries(ctx context.Context, symbol, interval string, size int) (*twelvedata.Series, error)
	Indicator(ctx context.Context, name, symbol, interval, output string, params map[string]string, size int) (map[string]float64, error)
	Fundamentals(ctx context.Context, endpoint, symbol string) (any, error)
}

// Day is one closed daily candle with every operand value a rule needs.
type Day struct {
	Date     string
	Snapshot rule.MapSnapshot
}

// Loader builds days for a rule and symbol from the API.
type Loader struct {
	src Source
	now func() time.Time
}

// NewLoader returns a loader on src.
func NewLoader(src Source) *Loader { return &Loader{src: src, now: time.Now} }

// Days returns up to window closed daily candles plus extraCandles of
// context before them, oldest first.
func (l *Loader) Days(ctx context.Context, r *rule.Rule, sym string, window int) ([]Day, error) {
	size := max(window+extraCandles, sharedHistory)
	series, err := l.src.TimeSeries(ctx, sym, rule.Interval1Day, size)
	if err != nil {
		return nil, upstream(sym, err)
	}
	candles := l.closed(series)
	days := make([]Day, len(candles))
	for i, c := range candles {
		days[i] = Day{Date: c.Date, Snapshot: rule.MapSnapshot{rule.PriceKey: c.Close}}
	}
	if err := l.fill(ctx, r, sym, days, size); err != nil {
		return nil, err
	}
	return days, nil
}

// fill adds indicator and field values to each day's snapshot.
func (l *Loader) fill(ctx context.Context, r *rule.Rule, sym string, days []Day, size int) error {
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
			vals, err = l.src.Indicator(ctx, o.Name, sym, o.Interval.Name, o.Output, o.Params, size)
			if err != nil {
				err = upstream(sym, err)
				return
			}
			for _, d := range days {
				if v, ok := vals[d.Date]; ok {
					d.Snapshot[o.Key()] = v
				}
			}
		case rule.Field:
			var doc any
			doc, err = l.src.Fundamentals(ctx, o.Endpoint, sym)
			if err != nil {
				err = upstream(sym, err)
				return
			}
			// A field is the current value: the same on every day.
			if v, ok := fieldValue(doc, o); ok {
				for _, d := range days {
					d.Snapshot[o.Key()] = v
				}
			}
		}
	})
	return err
}

// closed drops today's candle while it is still open.
func (l *Loader) closed(series *twelvedata.Series) []twelvedata.Candle {
	c := series.Candles
	if len(c) == 0 {
		return c
	}
	loc := time.UTC
	if series.Timezone != "" {
		if tz, err := time.LoadLocation(series.Timezone); err == nil {
			loc = tz
		}
	}
	now := l.now().In(loc)
	today := now.Format(dateLayout)
	last := c[len(c)-1].Date
	if len(last) > len(dateLayout) {
		last = last[:len(dateLayout)]
	}
	// Crypto and forex trade around the clock: today's candle is open until
	// midnight UTC. Exchange-listed instruments close at the end of the session.
	open := last >= today && (series.Timezone == "" || now.Hour() < marketCloseHour)
	if open {
		return c[:len(c)-1]
	}
	return c
}

// fieldValue finds a field in its endpoint's response. The path is read from
// the response root (earnings.earnings.0.surprise_prc), or else under the key
// named like the endpoint, which is how /statistics wraps its document:
// statistics.valuations_metrics.trailing_pe.
func fieldValue(doc any, f rule.Field) (float64, bool) {
	if v, ok := Lookup(doc, f.Path); ok {
		return v, true
	}
	return Lookup(doc, append([]string{f.Endpoint}, f.Path...))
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
	if errors.As(err, &apiErr) {
		switch apiErr.Code {
		case http.StatusBadRequest, http.StatusNotFound:
			// The provider's own wording names its parameters, not ours.
			slog.Info("market data request rejected", "symbol", sym, "code", apiErr.Code, "message", apiErr.Message)
			return apperr.Invalid("%s: unknown symbol, or no daily data for an indicator or field of this rule", sym)
		}
	}
	slog.Warn("market data unavailable", "symbol", sym, "err", err)
	return apperr.Upstream("%s: market data is unavailable right now, try again shortly", sym)
}
