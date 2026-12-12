// Package news fires event rules on fresh news items: each press release
// that reaches the API after a rule starts watching fires that rule once.
package news

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/hegdemanu/hackathon-backend/app/alert"
	"github.com/hegdemanu/hackathon-backend/app/rule"
	"github.com/hegdemanu/hackathon-backend/internal/obs"
	"github.com/hegdemanu/hackathon-backend/internal/twelvedata"
)

const (
	// itemsPerPage is the API's maximum page size.
	itemsPerPage = 10
	// maxPages bounds the pages read for one symbol in one poll, when more
	// items than a page were published since the last poll.
	maxPages = 3
	// maxPublishDelay is how long before a rule's creation an item may be
	// dated and still count as fresh: releases reach the API minutes after
	// their datetime, and an item older than this is a backfill, not news.
	maxPublishDelay = 24 * time.Hour
)

// Source returns one page of a symbol's news, newest first; pages count
// from 1.
type Source interface {
	News(ctx context.Context, symbol string, size, page int) ([]twelvedata.NewsItem, error)
}

// Worker polls news for every symbol that has news rules. One call per
// symbol serves all its rules, so cost grows with symbols, not users.
//
// An item fires a rule when it is new to that rule: dated after the rule
// was created, or dated a little before but not yet out when the rule first
// polled its symbol (the baseline). The baseline and every fired item are
// stored per (rule, symbol, item), so restarts and repeated polls never fire
// an item twice.
type Worker struct {
	src         Source
	repo        *Repository
	every       time.Duration
	concurrency int
	now         func() time.Time
	// kick wakes Run to baseline symbols of new rules without waiting for
	// the next scheduled poll.
	kick chan struct{}

	mu       sync.Mutex
	bySymbol map[string]map[string]*rule.Rule
	// newest is the latest item datetime seen per symbol; a poll pages back
	// only as far as it.
	newest map[string]time.Time
	// pending are symbols with rules that have not polled them yet.
	pending map[string]bool
}

// NewWorker returns a news worker polling every interval.
func NewWorker(src Source, repo *Repository, every time.Duration, concurrency int) *Worker {
	return &Worker{
		src: src, repo: repo, every: every, concurrency: concurrency, now: time.Now,
		kick:     make(chan struct{}, 1),
		bySymbol: map[string]map[string]*rule.Rule{},
		newest:   map[string]time.Time{},
		pending:  map[string]bool{},
	}
}

func isNews(r *rule.Rule) bool { return r.Event != nil && r.Event.Type == rule.EventNews }

// RuleAdded implements rule.Listener.
func (w *Worker) RuleAdded(r *rule.Rule) {
	if !isNews(r) {
		return
	}
	w.mu.Lock()
	for _, sym := range r.Symbols {
		if w.bySymbol[sym] == nil {
			w.bySymbol[sym] = map[string]*rule.Rule{}
		}
		w.bySymbol[sym][r.ID] = r
		w.pending[sym] = true
	}
	w.mu.Unlock()
	select {
	case w.kick <- struct{}{}:
	default: // a kick is already queued and will pick these symbols up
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
			delete(w.newest, sym)
			delete(w.pending, sym)
		}
	}
	w.mu.Unlock()
	if err := w.repo.delete(r.ID); err != nil {
		obs.StoreErrors.WithLabelValues(obs.OpNewsState).Inc()
		slog.Error("delete news state", "rule", r.ID, "err", err)
	}
}

// Run polls every symbol on schedule, and new rules' symbols right away,
// until ctx ends, as background work that leaves each minute's reserved
// credits to backtests. Polls never overlap, so a symbol is polled by one
// goroutine at a time.
func (w *Worker) Run(ctx context.Context) {
	ctx = twelvedata.WithPriority(ctx, twelvedata.Background)
	ticker := time.NewTicker(w.every)
	defer ticker.Stop()
	w.pollAll(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.pollAll(ctx)
		case <-w.kick:
			w.pollPending(ctx)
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
	w.pollSymbols(ctx, symbols)
}

func (w *Worker) pollPending(ctx context.Context) {
	w.mu.Lock()
	symbols := make([]string, 0, len(w.pending))
	for sym := range w.pending {
		symbols = append(symbols, sym)
	}
	w.mu.Unlock()
	w.pollSymbols(ctx, symbols)
}

func (w *Worker) pollSymbols(ctx context.Context, symbols []string) {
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

// poll fetches sym's latest items and fires its rules on the new ones.
func (w *Worker) poll(ctx context.Context, sym string) error {
	w.mu.Lock()
	rules := make([]*rule.Rule, 0, len(w.bySymbol[sym]))
	for _, r := range w.bySymbol[sym] {
		rules = append(rules, r)
	}
	since, polled := w.newest[sym]
	w.mu.Unlock()
	if len(rules) == 0 {
		return nil
	}
	if !polled {
		since = earliestCreated(rules).Add(-maxPublishDelay)
	}
	items, err := w.fetch(ctx, sym, since)
	if err != nil {
		return err
	}
	for _, r := range rules {
		if err := w.apply(r, sym, items); err != nil {
			return err
		}
	}
	w.mu.Lock()
	delete(w.pending, sym)
	if len(items) > 0 && items[0].Datetime.After(w.newest[sym]) {
		w.newest[sym] = items[0].Datetime
	}
	w.mu.Unlock()
	return nil
}

// fetch reads pages, newest first, until a page is short, reaches back to
// since, or maxPages is hit.
func (w *Worker) fetch(ctx context.Context, sym string, since time.Time) ([]twelvedata.NewsItem, error) {
	var items []twelvedata.NewsItem
	for page := 1; page <= maxPages; page++ {
		batch, err := w.src.News(ctx, sym, itemsPerPage, page)
		if err != nil {
			return nil, err
		}
		items = append(items, batch...)
		if len(batch) < itemsPerPage || !batch[len(batch)-1].Datetime.After(since) {
			break
		}
	}
	return items, nil
}

// apply records r's baseline for sym on its first poll, then fires r once
// for each new matching item.
func (w *Worker) apply(r *rule.Rule, sym string, items []twelvedata.NewsItem) error {
	done, err := w.repo.baselined(r.ID, sym)
	if err != nil {
		return err
	}
	if !done {
		var old []string
		for _, item := range items {
			if !item.Datetime.After(r.CreatedAt) {
				old = append(old, item.ID)
			}
		}
		if err := w.repo.saveBaseline(r.ID, sym, old); err != nil {
			return err
		}
	}
	for _, item := range items {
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
	return nil
}

// fresh reports whether item may fire r: recent enough to be news and
// matching the rule's filter. Whether r already saw it is the repository's
// call.
func fresh(r *rule.Rule, item twelvedata.NewsItem) bool {
	if item.ID == "" || item.Datetime.Before(r.CreatedAt.Add(-maxPublishDelay)) {
		return false
	}
	return r.Event.Match == "" || strings.Contains(strings.ToLower(item.Title), strings.ToLower(r.Event.Match))
}

func earliestCreated(rules []*rule.Rule) time.Time {
	first := rules[0].CreatedAt
	for _, r := range rules[1:] {
		if r.CreatedAt.Before(first) {
			first = r.CreatedAt
		}
	}
	return first
}
