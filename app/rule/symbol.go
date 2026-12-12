package rule

import "strings"

// SymbolResolver maps a symbol as a trader typed it to the provider's
// spelling, so "eur/usd" and "EUR/USD" name the same instrument on rules and
// on ticks alike.
type SymbolResolver interface {
	Canonical(typed string) string
}

// UpperCase is the resolver used when no symbol catalog is wired in: it
// upper-cases, which is the provider's spelling for almost every symbol.
type UpperCase struct{}

// Canonical implements SymbolResolver.
func (UpperCase) Canonical(typed string) string { return strings.ToUpper(typed) }

// NormalizeSymbol trims sym and resolves its case. Eval symbols are kept as
// sent: they exist only in the caller's ticks, so their spelling is theirs.
func NormalizeSymbol(sym string, r SymbolResolver) string {
	sym = strings.TrimSpace(sym)
	if sym == "" || IsEval(sym) {
		return sym
	}
	return r.Canonical(sym)
}
