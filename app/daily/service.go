package daily

import (
	"context"
	"sync"

	"github.com/hegdemanu/hackathon-backend/app/rule"
	"github.com/hegdemanu/hackathon-backend/internal/apperr"
)

// MaxDays bounds a backtest window.
const MaxDays = 1000

// Alert is what a rule would have fired on one daily candle.
type Alert struct {
	Symbol      string             `json:"symbol"`
	TriggeredAt string             `json:"triggered_at"`
	Values      map[string]float64 `json:"values"`
}

// Service runs backtests.
type Service struct{ loader *Loader }

// NewService returns a backtest service.
func NewService(loader *Loader) *Service { return &Service{loader: loader} }

// Backtest evaluates r on each of the last days closed daily candles of each
// symbol, symbols in parallel.
func (s *Service) Backtest(ctx context.Context, r *rule.Rule, days int) ([]Alert, error) {
	if days < 1 || days > MaxDays {
		return nil, apperr.Invalid("days must be between 1 and %d", MaxDays)
	}
	if r.Condition == nil {
		return nil, apperr.Invalid("backtest needs a rule with a condition; event rules fire on live items only")
	}
	if r.Intraday() {
		return nil, apperr.Invalid("backtest runs on daily candles; this rule uses intraday indicators")
	}
	for _, sym := range r.Symbols {
		if rule.IsEval(sym) {
			return nil, apperr.Invalid("%s gets its ticks from /eval/ticks and has no daily history to backtest", sym)
		}
	}
	results := make([][]Alert, len(r.Symbols))
	errs := make([]error, len(r.Symbols))
	var wg sync.WaitGroup
	for i, sym := range r.Symbols {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], errs[i] = s.backtestSymbol(ctx, r, sym, days)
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

func (s *Service) backtestSymbol(ctx context.Context, r *rule.Rule, sym string, window int) ([]Alert, error) {
	days, err := s.loader.Days(ctx, r, sym, window)
	if err != nil {
		return nil, err
	}
	start := max(len(days)-window, 0)
	// The window starts in the state the day before it ended in: a rule
	// fires on a day its condition becomes true, so a condition that held
	// before the window opened does not fire in it. This matches the
	// organizers' public case F03 (a field true all window long, no alert).
	active := start > 0 && evaluate(r, days, start-1, nil)
	var out []Alert
	for i := start; i < len(days); i++ {
		values := map[string]float64{}
		ok := evaluate(r, days, i, values)
		if ok && !active {
			out = append(out, Alert{Symbol: sym, TriggeredAt: days[i].Date, Values: values})
		}
		active = ok
	}
	return out, nil
}

// evaluate decides r on day i, with day i-1 as the previous value.
func evaluate(r *rule.Rule, days []Day, i int, values map[string]float64) bool {
	var prev rule.Snapshot
	if i > 0 {
		prev = days[i-1].Snapshot
	}
	return r.Condition.Evaluate(days[i].Snapshot, prev, values)
}
