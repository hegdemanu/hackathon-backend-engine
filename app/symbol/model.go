// Package symbol is the searchable catalog of instruments a trader can
// watch: Twelve Data's stock, forex and crypto lists, loaded at startup,
// refreshed daily and held in memory.
package symbol

// Kind is the asset class of an instrument.
type Kind string

// Asset classes, one per reference list.
const (
	KindStock  = Kind("stock")
	KindForex  = Kind("forex")
	KindCrypto = Kind("crypto")
)

// kinds maps a ?kind= value to its asset class.
var kinds = map[string]Kind{string(KindStock): KindStock, string(KindForex): KindForex, string(KindCrypto): KindCrypto}

// Instrument is one search result.
type Instrument struct {
	Symbol   string `json:"symbol"`
	Name     string `json:"name"`
	Exchange string `json:"exchange,omitempty"`
	// Type is the provider's instrument type for stocks (Common Stock, ETF,
	// REIT...), and the currency group for forex (Major, Exotic...).
	Type     string `json:"type,omitempty"`
	Kind     Kind   `json:"kind"`
	Country  string `json:"country,omitempty"`
	Currency string `json:"currency,omitempty"`
}

// Popular are the symbols offered before a trader types anything, most
// traded first across the three asset classes.
var Popular = []string{
	"BTC/USD", "ETH/USD", "EUR/USD", "GBP/USD", "USD/JPY",
	"AAPL", "MSFT", "NVDA", "TSLA", "AMZN",
}
