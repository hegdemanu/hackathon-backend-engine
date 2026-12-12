package stream

import (
	"strings"
	"testing"

	"github.com/hegdemanu/hackathon-backend/app/rule"
)

// Ticks are spelled like rules, so "eur/usd" ticks reach "EUR/USD" rules.
func TestDecodeTicksNormalizesSymbols(t *testing.T) {
	body := `{"ticks":[
		{"symbol":" eur/usd","price":1.08,"timestamp":"2026-12-12T15:00:00Z"},
		{"symbol":"EVAL:a","price":1,"timestamp":"2026-12-12T15:00:00Z"}]}`
	ticks, err := decodeTicks(strings.NewReader(body), rule.UpperCase{})
	if err != nil {
		t.Fatal(err)
	}
	if ticks[0].Symbol != "EUR/USD" || ticks[1].Symbol != "EVAL:a" {
		t.Fatalf("symbols = %q, %q; want EUR/USD and EVAL:a as sent", ticks[0].Symbol, ticks[1].Symbol)
	}
}
