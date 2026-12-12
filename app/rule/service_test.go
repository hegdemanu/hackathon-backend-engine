package rule

import (
	"strings"
	"testing"

	"github.com/hegdemanu/hackathon-backend/internal/apperr"
)

func TestParseRule(t *testing.T) {
	tests := []struct {
		name, body, want string
	}{
		{"malformed json", `{"name": `, "not valid JSON"},
		{"empty symbols", `{"symbols":[],"condition":{"left":{"price":{}},"op":"gt","right":{"value":1}}}`, "non-empty array"},
		{"blank symbol", `{"symbols":[" "],"condition":{"left":{"price":{}},"op":"gt","right":{"value":1}}}`, "symbols[0]"},
		{"no condition", `{"symbols":["AAPL"]}`, "condition is required"},
		{"mixed kinds", `{"symbols":["AAPL"],"condition":{"all":[
			{"left":{"indicator":{"name":"rsi","interval":"5min","time_period":14}},"op":"lt","right":{"value":30}},
			{"left":{"field":"statistics.valuations_metrics.trailing_pe"},"op":"lt","right":{"value":30}}]}}`, "mixes intraday"},
		{"stream and 1day indicators", `{"symbols":["AAPL"],"condition":{"left":{"indicator":{"name":"ema","interval":"1h","time_period":9}},"op":"gt",
			"right":{"indicator":{"name":"sma","interval":"1day","time_period":50}}}}`, "mixes intraday"},
		{"unknown output, daily", `{"symbols":["AAPL"],"condition":{"left":{"indicator":{"name":"macd","interval":"1day","output":"macd_line"}},"op":"gt","right":{"value":0}}}`, "no output"},
		{"unknown output, stream", `{"symbols":["AAPL"],"condition":{"left":{"indicator":{"name":"bbands","interval":"5min","output":"top"}},"op":"lt","right":{"price":{}}}}`, "no output"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse("u", strings.NewReader(tt.body))
			if apperr.KindOf(err) != apperr.KindInvalid || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want invalid containing %q", err, tt.want)
			}
		})
	}
}

func TestParseRuleDedupesSymbols(t *testing.T) {
	r, err := Parse("u", strings.NewReader(`{"symbols":["AAPL"," AAPL","MSFT"],"condition":{"left":{"price":{}},"op":"gt","right":{"value":1}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(r.Symbols, ",") != "AAPL,MSFT" {
		t.Fatalf("symbols = %v", r.Symbols)
	}
	if r.Daily() || r.Intraday() {
		t.Fatal("a price rule runs on both the stream and backtests")
	}
}
