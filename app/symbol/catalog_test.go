package symbol

import (
	"fmt"
	"slices"
	"testing"
)

func testCatalog() *Catalog {
	c := NewCatalog()
	c.Replace([]Instrument{
		{Symbol: "AAPL", Name: "Apple Inc", Exchange: "NASDAQ", Type: "Common Stock", Kind: KindStock, Country: usCountry, Currency: usdCurrency},
		{Symbol: "AAP", Name: "Advance Auto Parts", Exchange: "NYSE", Type: "Common Stock", Kind: KindStock, Country: usCountry, Currency: usdCurrency},
		{Symbol: "APLE", Name: "Apple Hospitality REIT", Exchange: "NYSE", Type: "REIT", Kind: KindStock, Country: usCountry, Currency: usdCurrency},
		{Symbol: "BTC", Name: "BTC Health", Exchange: "ASX", Kind: KindStock, Country: "Australia", Currency: "AUD"},
		{Symbol: "PINE", Name: "Pineapple Energy", Exchange: "NASDAQ", Kind: KindStock, Country: usCountry, Currency: usdCurrency},
		{Symbol: "BTC/TRY", Name: "Bitcoin / Turkish Lira", Kind: KindCrypto, Currency: "TRY"},
		{Symbol: "BTC/USD", Name: "Bitcoin / US Dollar", Kind: KindCrypto, Currency: usdCurrency},
		{Symbol: "0xBTC/USD", Name: "0xBitcoin / US Dollar", Kind: KindCrypto, Currency: usdCurrency},
		{Symbol: "EUR/USD", Name: "Euro / US Dollar", Type: "Major", Kind: KindForex, Currency: usdCurrency},
	})
	return c
}

func symbols(items []Instrument) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.Symbol
	}
	return out
}

func TestSearchRanksTickerBeforeName(t *testing.T) {
	c := testCatalog()
	tests := []struct {
		query string
		kind  Kind
		limit int
		want  []string
	}{
		{"aap", "", 10, []string{"AAPL", "AAP"}},
		{"aapl", "", 10, []string{"AAPL"}},
		{"apple", "", 10, []string{"AAPL", "APLE", "PINE"}},
		{"btc", "", 10, []string{"BTC/USD", "BTC", "BTC/TRY", "0xBTC/USD"}},
		{"btc", "", 1, []string{"BTC/USD"}},
		{"usd", KindForex, 10, []string{"EUR/USD"}},
		{"bitcoin", KindStock, 10, []string{}},
		{"", "", 10, []string{"BTC/USD", "EUR/USD", "AAPL"}},
		{"", KindForex, 10, []string{"EUR/USD"}},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("%s/%s/%d", tt.query, tt.kind, tt.limit), func(t *testing.T) {
			if got := symbols(c.Search(tt.query, tt.kind, tt.limit)); !slices.Equal(got, tt.want) {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestCanonicalKeepsProviderSpelling(t *testing.T) {
	c := testCatalog()
	tests := []struct{ typed, want string }{
		{"aapl", "AAPL"},
		{"0xbtc/usd", "0xBTC/USD"},
		{"0xBTC/USD", "0xBTC/USD"},
		{"unlisted", "UNLISTED"},
	}
	for _, tt := range tests {
		if got := c.Canonical(tt.typed); got != tt.want {
			t.Errorf("Canonical(%q) = %q, want %q", tt.typed, got, tt.want)
		}
	}
	if got := NewCatalog().Canonical("aapl"); got != "AAPL" {
		t.Errorf("empty catalog: Canonical = %q, want AAPL", got)
	}
}

// benchCatalogSize is about the provider's real catalog after one row per
// symbol: 154k stocks plus 3k pairs.
const benchCatalogSize = 160_000

func BenchmarkSearch(b *testing.B) {
	items := make([]Instrument, benchCatalogSize)
	for i := range items {
		items[i] = Instrument{Symbol: fmt.Sprintf("S%06d", i), Name: fmt.Sprintf("Company number %d holdings", i), Kind: KindStock}
	}
	c := NewCatalog()
	c.Replace(items)
	for _, q := range []string{"S0001", "holdings 4242", "zzz"} {
		b.Run(q, func(b *testing.B) {
			for b.Loop() {
				c.Search(q, "", defaultLimit)
			}
		})
	}
}
