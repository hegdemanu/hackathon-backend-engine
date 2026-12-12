package symbol

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/hegdemanu/hackathon-backend/internal/obs"
	"github.com/hegdemanu/hackathon-backend/internal/twelvedata"
)

// Refresh schedule. The lists change when instruments list or delist, so
// one refresh a day (three credits) keeps them current; a failed refresh
// keeps the previous catalog and tries again sooner.
const (
	refreshEvery = 24 * time.Hour
	retryEvery   = 5 * time.Minute
)

// Currency pairs: pairSeparator joins the currency names ("Euro / US
// Dollar"), and the quote currency's code follows symbolSeparator in the
// symbol ("EUR/USD"), as the lists give only its name.
const (
	pairSeparator   = " / "
	symbolSeparator = "/"
)

// Source streams a reference list.
type Source interface {
	Instruments(ctx context.Context, list twelvedata.List, each func(twelvedata.Instrument)) error
}

// sources are the lists the catalog is built from. Pairs load first, so a
// pair symbol is never shadowed by a stock row.
var sources = []struct {
	list twelvedata.List
	kind Kind
}{
	{twelvedata.ListForex, KindForex},
	{twelvedata.ListCrypto, KindCrypto},
	{twelvedata.ListStocks, KindStock},
}

// Worker keeps a catalog loaded from the provider's lists.
type Worker struct {
	src     Source
	catalog *Catalog
}

// NewWorker returns a worker that fills catalog from src.
func NewWorker(src Source, catalog *Catalog) *Worker {
	return &Worker{src: src, catalog: catalog}
}

// Run loads the catalog now and refreshes it daily until ctx ends, as
// background work that leaves interactive credits to backtests.
func (w *Worker) Run(ctx context.Context) {
	ctx = twelvedata.WithPriority(ctx, twelvedata.Background)
	for {
		next := refreshEvery
		if err := w.Refresh(ctx); err != nil {
			if ctx.Err() != nil {
				return
			}
			slog.Warn("symbol catalog refresh failed, keeping the previous one", obs.KeyErr, err, "retry_in", retryEvery.String())
			next = retryEvery
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(next):
		}
	}
}

// Refresh reloads every list and swaps the catalog only if all loaded.
func (w *Worker) Refresh(ctx context.Context) error {
	start := time.Now()
	b := newBuilder()
	for _, s := range sources {
		if err := w.src.Instruments(ctx, s.list, func(row twelvedata.Instrument) { b.add(s.kind, row) }); err != nil {
			return fmt.Errorf("load %s: %w", s.list, err)
		}
	}
	w.catalog.Replace(b.items)
	slog.Info("symbol catalog loaded", "instruments", len(b.items), "dur_ms", time.Since(start).Milliseconds())
	return nil
}

// builder turns list rows into instruments, one per symbol. Exchanges,
// countries and types repeat across hundreds of thousands of rows, so they
// are interned to keep the catalog small.
type builder struct {
	items []Instrument
	bySym map[string]int
	strs  map[string]string
}

func newBuilder() *builder {
	return &builder{bySym: map[string]int{}, strs: map[string]string{}}
}

func (b *builder) intern(s string) string {
	if v, ok := b.strs[s]; ok {
		return v
	}
	b.strs[s] = s
	return s
}

func (b *builder) add(kind Kind, row twelvedata.Instrument) {
	if row.Symbol == "" {
		return
	}
	it := Instrument{Symbol: row.Symbol, Kind: kind}
	switch kind {
	case KindStock:
		it.Name, it.Exchange, it.Type = row.Name, b.intern(row.Exchange), b.intern(row.Type)
		it.Country, it.Currency = b.intern(row.Country), b.intern(row.Currency)
	case KindForex:
		it.Name, it.Type = row.CurrencyBase+pairSeparator+row.CurrencyQuote, b.intern(row.CurrencyGroup)
		it.Currency = b.intern(quoteCode(row.Symbol))
	case KindCrypto:
		it.Name, it.Currency = row.CurrencyBase+pairSeparator+row.CurrencyQuote, b.intern(quoteCode(row.Symbol))
		if len(row.AvailableExchanges) > 0 {
			it.Exchange = b.intern(row.AvailableExchanges[0])
		}
	}
	pos, seen := b.bySym[it.Symbol]
	switch {
	case !seen:
		b.bySym[it.Symbol] = len(b.items)
		b.items = append(b.items, it)
	case b.items[pos].Kind == kind && b.items[pos].Country != usCountry && it.Country == usCountry:
		// A stock listed on many exchanges keeps its US listing, the one
		// the bare symbol means at the provider.
		b.items[pos] = it
	}
}

// quoteCode is the quote currency of a pair symbol: USD for "BTC/USD".
func quoteCode(pair string) string {
	_, quote, _ := strings.Cut(pair, symbolSeparator)
	return quote
}
