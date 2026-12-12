// Package news fires event rules on fresh news items: each item published
// after a rule was created fires that rule once.
package news

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/hegdemanu/hackathon-backend/app/alert"
	"github.com/hegdemanu/hackathon-backend/app/rule"
	"github.com/hegdemanu/hackathon-backend/internal/twelvedata"
)

// itemsPerPoll is the API's maximum page: enough that a busy symbol does not
// publish more items than one poll sees.
const itemsPerPoll = 10

// Source returns a symbol's latest news, newest first.
type Source interface {
	News(ctx context.Context, symbol string, size int) ([]twelvedata.NewsItem, error)
}

// Worker polls news for every symbol that has news rules. One call per
// symbol serves all its rules, so cost grows with symbols, not users.
type Worker struct {
	src         Source
	repo        *Repository
	every       time.Duration
	concurrency int
	now         func() time.Time

	mu       sync.Mutex
	bySymbol map[string]map[string]*rule.Rule
}

// NewWorker returns a news worker polling every interval.
func NewWorker(src Source, repo *Repository, every time.Duration, concurrency int) *Worker {
	return &Worker{src: src, repo: repo, every: every, concurrency: concurrency, now: time.Now,
		bySymbol: map[string]map[string]*rule.Rule{}}
}

func isNews(r *rule.Rule) bool { return r.Event != nil && r.Event.Type == rule.EventNews }

// RuleAdded implements rule.Listener.
func (w *Worker) RuleAdded(r *rule.Rule) {
	if !isNews(r) {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, sym := range r.Symbols {
		if w.bySymbol[sym] == nil {
			w.bySymbol[sym] = map[string]*rule.Rule{}
		}
		w.bySymbol[sym][r.ID] = r
	}
}

// RuleDeleted implements rule.Listener.
func (w *Worker) RuleDeleted(r *rule.Rule) {
	if !isNews(r) {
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
	if err := w.repo.delete(r.ID); err != nil {
		slog.Error("delete news state", "rule", r.ID, "err", err)
	}
}

// Run polls until ctx ends.
func (w *Worker) Run(ctx context.Context) {
	ticker := time.NewTicker(w.every)
	defer ticker.Stop()
	for {
		w.pollAll(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (w *Worker) pollAll(ctx context.Context) {
	w.mu.Lock()
	symbols := make([]string, 0, len(w.bySymbol))
	for sym := range w.bySymbol {
		symbols = append(symbols, sym)
	}
	w.mu.Unlock()

	queue := make(chan string)
	var wg sync.WaitGroup
	for range min(w.concurrency, len(symbols)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for sym := range queue {
				if err := w.poll(ctx, sym); err != nil {
					slog.Warn("news poll failed", "symbol", sym, "err", err)
				}
			}
		}()
	}
	for _, sym := range symbols {
		select {
		case queue <- sym:
		case <-ctx.Done():
		}
	}
	close(queue)
	wg.Wait()
}

func (w *Worker) poll(ctx context.Context, sym string) error {
	items, err := w.src.News(ctx, sym, itemsPerPoll)
	if err != nil {
		return err
	}
	w.mu.Lock()
	rules := make([]*rule.Rule, 0, len(w.bySymbol[sym]))
	for _, r := range w.bySymbol[sym] {
		rules = append(rules, r)
	}
	w.mu.Unlock()
	for _, item := range items {
		for _, r := range rules {
			if !fresh(r, item) {
				continue
			}
			a := &alert.Alert{
				UserID: r.UserID, RuleID: r.ID, RuleName: r.Name, Symbol: sym,
				TriggeredAt: item.Datetime.UTC(), DetectedAt: w.now().UTC(),
				Values: map[string]float64{}, Message: item.Title,
			}
			if _, err := w.repo.fire(a, item.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

// fresh reports whether item is news for r: published after the rule was
// created and matching its filter.
func fresh(r *rule.Rule, item twelvedata.NewsItem) bool {
	if item.ID == "" || !item.Datetime.After(r.CreatedAt) {
		return false
	}
	return r.Event.Match == "" || strings.Contains(strings.ToLower(item.Title), strings.ToLower(r.Event.Match))
}
