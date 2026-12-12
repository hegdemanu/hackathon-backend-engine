package rule

import (
	"strings"
	"testing"
)

// mapResolver spells the symbols it knows its own way, as a catalog does.
type mapResolver map[string]string

func (m mapResolver) Canonical(typed string) string {
	if s, ok := m[strings.ToUpper(typed)]; ok {
		return s
	}
	return strings.ToUpper(typed)
}

func TestNormalizeSymbol(t *testing.T) {
	catalog := mapResolver{"0XBTC/USD": "0xBTC/USD"}
	tests := []struct{ in, want string }{
		{" eur/usd ", "EUR/USD"},
		{"aapl", "AAPL"},
		{"0xbtc/usd", "0xBTC/USD"},
		{"EVAL:mixedCase", "EVAL:mixedCase"},
		{"  ", ""},
	}
	for _, tt := range tests {
		if got := NormalizeSymbol(tt.in, catalog); got != tt.want {
			t.Errorf("NormalizeSymbol(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestParseNormalizesAndDedupesSymbolCase(t *testing.T) {
	body := `{"symbols":["eur/usd","EUR/USD","EVAL:a"],"condition":{"left":{"price":{}},"op":"gt","right":{"value":1}}}`
	r, err := Parse("u", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(r.Symbols, ","); got != "EUR/USD,EVAL:a" {
		t.Fatalf("symbols = %s, want EUR/USD,EVAL:a", got)
	}
}
