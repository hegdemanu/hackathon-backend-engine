package symbol

import (
	"context"
	"errors"
	"testing"

	"github.com/hegdemanu/hackathon-backend/internal/twelvedata"
)

// fakeLists serves fixed rows per list, or fails the lists in failing.
type fakeLists struct {
	rows    map[twelvedata.List][]twelvedata.Instrument
	failing map[twelvedata.List]bool
}

var errListDown = errors.New("list down")

func (f fakeLists) Instruments(_ context.Context, list twelvedata.List, each func(twelvedata.Instrument)) error {
	if f.failing[list] {
		return errListDown
	}
	for _, r := range f.rows[list] {
		each(r)
	}
	return nil
}

var testRows = map[twelvedata.List][]twelvedata.Instrument{
	twelvedata.ListForex:  {{Symbol: "EUR/USD", CurrencyBase: "Euro", CurrencyQuote: "US Dollar", CurrencyGroup: "Major"}},
	twelvedata.ListCrypto: {{Symbol: "BTC/USD", CurrencyBase: "Bitcoin", CurrencyQuote: "US Dollar", AvailableExchanges: []string{"Binance", "Coinbase Pro"}}},
	twelvedata.ListStocks: {
		{Symbol: "AAPL", Name: "Apple Inc", Exchange: "Munich", Country: "Germany", Currency: "EUR", Type: "Common Stock"},
		{Symbol: "AAPL", Name: "Apple Inc", Exchange: "NASDAQ", Country: usCountry, Currency: usdCurrency, Type: "Common Stock"},
		{Symbol: "AAPL", Name: "Apple Inc", Exchange: "XHAN", Country: "Germany", Currency: "EUR", Type: "Common Stock"},
		{Symbol: ""},
	},
}

func TestRefreshBuildsOneInstrumentPerSymbol(t *testing.T) {
	c := NewCatalog()
	if err := NewWorker(fakeLists{rows: testRows}, c).Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if c.Len() != 3 {
		t.Fatalf("catalog has %d instruments, want 3", c.Len())
	}
	want := map[string]Instrument{
		"AAPL":    {Symbol: "AAPL", Name: "Apple Inc", Exchange: "NASDAQ", Type: "Common Stock", Kind: KindStock, Country: usCountry, Currency: usdCurrency},
		"EUR/USD": {Symbol: "EUR/USD", Name: "Euro / US Dollar", Type: "Major", Kind: KindForex, Currency: usdCurrency},
		"BTC/USD": {Symbol: "BTC/USD", Name: "Bitcoin / US Dollar", Exchange: "Binance", Kind: KindCrypto, Currency: usdCurrency},
	}
	for sym, w := range want {
		got := c.Search(sym, "", 1)
		if len(got) != 1 || got[0] != w {
			t.Errorf("%s: got %+v, want %+v", sym, got, w)
		}
	}
}

func TestFailedRefreshKeepsPreviousCatalog(t *testing.T) {
	c := NewCatalog()
	w := NewWorker(fakeLists{rows: testRows}, c)
	if err := w.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	w.src = fakeLists{rows: testRows, failing: map[twelvedata.List]bool{twelvedata.ListStocks: true}}
	if err := w.Refresh(context.Background()); !errors.Is(err, errListDown) {
		t.Fatalf("err = %v, want the list error", err)
	}
	if c.Len() != 3 {
		t.Fatalf("catalog has %d instruments, want the previous 3", c.Len())
	}
}
