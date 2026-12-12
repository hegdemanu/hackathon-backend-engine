package symbol

import (
	"cmp"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
)

// tier orders search matches: a better tier always ranks first.
type tier int

// Match tiers, best first.
const (
	tierExact        tier = iota // the ticker, ignoring case, or a popular symbol it starts
	tierSymbolPrefix             // the ticker starts with the query
	tierNamePrefix               // the name, or a word in it, starts with it
	tierContains                 // the ticker or name contains it
)

// wordSeparator starts a word inside an instrument name.
const wordSeparator = " "

// Instruments quoted in usdCurrency or listed in usCountry rank above
// others in the same tier: "AAPL" before its Frankfurt listing, "BTC/USD"
// before "BTC/TRY".
const (
	usdCurrency = "USD"
	usCountry   = "United States"
)

// index is an immutable snapshot of the catalog; a refresh swaps in a new
// one, so searches never lock.
type index struct {
	items []Instrument // sorted by keys
	keys  []string     // upper-cased symbols, sorted
	names []string     // lower-cased names
}

// Catalog is the in-memory symbol catalog. It is safe for concurrent use.
type Catalog struct {
	idx     atomic.Pointer[index]
	popular map[string]int // symbol to its position in Popular
}

// NewCatalog returns an empty catalog: searches find nothing and
// Canonical upper-cases until the first Replace.
func NewCatalog() *Catalog {
	c := &Catalog{popular: make(map[string]int, len(Popular))}
	for i, s := range Popular {
		c.popular[s] = i
	}
	c.idx.Store(&index{})
	return c
}

// Replace swaps in a new set of instruments.
func (c *Catalog) Replace(items []Instrument) {
	sorted := slices.Clone(items)
	slices.SortFunc(sorted, func(a, b Instrument) int {
		return cmp.Or(strings.Compare(strings.ToUpper(a.Symbol), strings.ToUpper(b.Symbol)), strings.Compare(a.Symbol, b.Symbol))
	})
	idx := &index{items: sorted, keys: make([]string, len(sorted)), names: make([]string, len(sorted))}
	for i, it := range sorted {
		idx.keys[i] = strings.ToUpper(it.Symbol)
		idx.names[i] = strings.ToLower(it.Name)
	}
	c.idx.Store(idx)
}

// Len is the number of instruments in the catalog.
func (c *Catalog) Len() int { return len(c.idx.Load().items) }

// Canonical spells typed as the provider does: unchanged if the catalog
// holds it exactly, the catalog's spelling if it holds it in another case
// ("0xbtc/usd" is "0xBTC/USD"), upper-cased otherwise. It implements
// rule.SymbolResolver.
func (c *Catalog) Canonical(typed string) string {
	key := strings.ToUpper(typed)
	idx := c.idx.Load()
	first := sort.SearchStrings(idx.keys, key)
	if first == len(idx.keys) || idx.keys[first] != key {
		return key
	}
	for i := first; i < len(idx.keys) && idx.keys[i] == key; i++ {
		if idx.items[i].Symbol == typed {
			return typed
		}
	}
	return idx.items[first].Symbol
}

// hit is one match with what it is ranked by.
type hit struct {
	pos  int
	tier tier
}

// Search returns up to limit instruments matching query by ticker or name,
// best first; kind, when not empty, keeps one asset class. An empty query
// returns the popular symbols the catalog holds.
func (c *Catalog) Search(query string, kind Kind, limit int) []Instrument {
	idx := c.idx.Load()
	query = strings.TrimSpace(query)
	if query == "" {
		return c.popularIn(idx, kind, limit)
	}
	key, name := strings.ToUpper(query), strings.ToLower(query)
	wanted := func(pos int) bool { return kind == "" || idx.items[pos].Kind == kind }

	// Ticker prefixes form one run of the sorted keys.
	var hits []hit
	start := sort.SearchStrings(idx.keys, key)
	end := start
	for ; end < len(idx.keys) && strings.HasPrefix(idx.keys[end], key); end++ {
		if !wanted(end) {
			continue
		}
		t := tierSymbolPrefix
		// A popular symbol ranks with exact tickers: "btc" means BTC/USD
		// to most traders, more than the stock named BTC.
		if _, popular := c.popular[idx.items[end].Symbol]; popular || idx.keys[end] == key {
			t = tierExact
		}
		hits = append(hits, hit{pos: end, tier: t})
	}
	// Name matches rank below every ticker prefix, so the full scan only
	// runs when the prefixes leave room.
	if len(hits) < limit {
		wordStart := wordSeparator + name
		for pos := range idx.items {
			if (pos >= start && pos < end) || !wanted(pos) {
				continue
			}
			switch n := idx.names[pos]; {
			case strings.HasPrefix(n, name) || strings.Contains(n, wordStart):
				hits = append(hits, hit{pos: pos, tier: tierNamePrefix})
			case strings.Contains(n, name) || strings.Contains(idx.keys[pos], key):
				hits = append(hits, hit{pos: pos, tier: tierContains})
			}
		}
	}
	slices.SortFunc(hits, func(a, b hit) int {
		x, y := idx.items[a.pos], idx.items[b.pos]
		return cmp.Or(cmp.Compare(a.tier, b.tier), cmp.Compare(c.rank(x), c.rank(y)),
			cmp.Compare(len(x.Symbol), len(y.Symbol)), cmp.Compare(a.pos, b.pos))
	})
	out := make([]Instrument, 0, min(limit, len(hits)))
	for _, h := range hits[:min(limit, len(hits))] {
		out = append(out, idx.items[h.pos])
	}
	return out
}

// rank puts popular symbols first, then US listings and USD quotes.
func (c *Catalog) rank(it Instrument) int {
	if i, ok := c.popular[it.Symbol]; ok {
		return i
	}
	if it.Country == usCountry || it.Currency == usdCurrency {
		return len(Popular)
	}
	return len(Popular) + 1
}

// popularIn returns the popular symbols of kind that idx holds, in order.
func (c *Catalog) popularIn(idx *index, kind Kind, limit int) []Instrument {
	out := make([]Instrument, 0, min(limit, len(Popular)))
	for _, sym := range Popular {
		if len(out) == limit {
			break
		}
		pos := sort.SearchStrings(idx.keys, sym)
		if pos == len(idx.keys) || idx.keys[pos] != sym {
			continue
		}
		if it := idx.items[pos]; kind == "" || it.Kind == kind {
			out = append(out, it)
		}
	}
	return out
}
