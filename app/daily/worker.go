package daily

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/hegdemanu/hackathon-backend/app/alert"
	"github.com/hegdemanu/hackathon-backend/app/rule"
	"github.com/hegdemanu/hackathon-backend/internal/obs"
	"github.com/hegdemanu/hackathon-backend/internal/twelvedata"
)

const (
	// newRuleBuffer bounds rules waiting for their first check.
	newRuleBuffer = 1024
	// latestWindow is how many closed candles a live check evaluates: only
	// the latest. Crossings read the candle before it from the same series.
	latestWindow = 1
)

// Worker checks daily rules on each new closed daily candle and records an
// alert when a rule becomes true. New rules are checked at once; all rules
// are rechecked every interval, and a candle is evaluated once per rule.
type Worker struct {
	loader      *Loader
	repo        *Repository
	every       time.Duration
	concurrency int
	now         func() time.Time

	mu       sync.Mutex
	bySymbol map[string]map[string]*rule.Rule
	added    chan *rule.Rule
}

// NewWorker returns a daily worker. concurrency bounds parallel checks; the
// Twelve Data limiter bounds the credits they spend.
func NewWorker(loader *Loader, repo *Repository, every time.Duration, concurrency int) *Worker {
	return &Worker{
		loader: loader, repo: repo, every: every, concurrency: concurrency, now: time.Now,
		bySymbol: map[string]map[string]*rule.Rule{},
		added:    make(chan *rule.Rule, newRuleBuffer),
	}
}

// RuleAdded implements rule.Listener.
func (w *Worker) RuleAdded(r *rule.Rule) {
	if !r.Daily() {
		return // decided by ticks on the stream
	}
	w.mu.Lock()
	for _, sym := range r.Symbols {
		if w.bySymbol[sym] == nil {
			w.bySymbol[sym] = map[string]*rule.Rule{}
		}
		w.bySymbol[sym][r.ID] = r
	}
	w.mu.Unlock()
	select {
	case w.added <- r:
	default: // the next full pass checks it
	}
}

// RuleDeleted implements rule.Listener.
func (w *Worker) RuleDeleted(r *rule.Rule) {
	if !r.Daily() {
		return
	}
	w.mu.Lock()
	for _, sym := range r.Symbols {
		delete(w.bySymbol[sym], r.ID)
		if len(w.bySymbol[sym]) == 0 {
			delete(w.bySymbol, sym)
		}
	}
	w.mu.Unlock()
	if err := w.repo.delete(r.ID, r.Symbols); err != nil {
		obs.StoreErrors.WithLabelValues(obs.OpDailyState).Inc()
		slog.Error("delete daily state", "rule", r.ID, "err", err)
	}
}

type job struct {
	rule   *rule.Rule
	symbol string
}

// Run checks rules until ctx ends. Its calls are background work: they
// leave each minute's reserved credits to backtests.
func (w *Worker) Run(ctx context.Context) {
	ctx = twelvedata.WithPriority(ctx, twelvedata.Background)
	ticker := time.NewTicker(w.every)
	defer ticker.Stop()
	w.checkAll(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case r := <-w.added:
			jobs := make([]job, 0, len(r.Symbols))
			for _, sym := range r.Symbols {
				jobs = append(jobs, job{r, sym})
			}
			w.run(ctx, jobs)
		case <-ticker.C:
			w.checkAll(ctx)
		}
	}
}

func (w *Worker) checkAll(ctx context.Context) {
	w.mu.Lock()
	var jobs []job
	for sym, rules := range w.bySymbol {
		for _, r := range rules {
			jobs = append(jobs, job{r, sym})
		}
	}
	w.mu.Unlock()
	w.run(ctx, jobs)
}

func (w *Worker) run(ctx context.Context, jobs []job) {
	queue := make(chan job)
	var wg sync.WaitGroup
	for range min(w.concurrency, len(jobs)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range queue {
				if err := w.check(ctx, j.rule, j.symbol); err != nil {
					slog.Warn("daily check failed", "rule", j.rule.ID, "symbol", j.symbol, "err", err)
				}
			}
		}()
	}
	for _, j := range jobs {
		select {
		case queue <- j:
		case <-ctx.Done():
		}
	}
	close(queue)
	wg.Wait()
}

// check evaluates the latest closed candle once and saves the outcome.
func (w *Worker) check(ctx context.Context, r *rule.Rule, sym string) error {
	days, err := w.loader.Days(ctx, r, sym, latestWindow)
	if err != nil || len(days) == 0 {
		return err
	}
	last := len(days) - 1
	prev, err := w.repo.get(r.ID, sym)
	if err != nil || prev.Date == days[last].Date {
		return err
	}
	values := map[string]float64{}
	ok := evaluate(r, days, last, values)
	var fired *alert.Alert
	if ok && !prev.Active {
		date := days[last].Date
		if len(date) < len(dateLayout) {
			return fmt.Errorf("%s: candle date %q is shorter than %s", sym, date, dateLayout)
		}
		day, err := time.Parse(dateLayout, date[:len(dateLayout)])
		if err != nil {
			return err
		}
		fired = &alert.Alert{
			UserID: r.UserID, RuleID: r.ID, RuleName: r.Name, Symbol: sym,
			TriggeredAt: day.UTC(), DetectedAt: w.now().UTC(), Values: values,
		}
	}
	return w.repo.save(r.ID, sym, state{Date: days[last].Date, Active: ok}, fired)
}
