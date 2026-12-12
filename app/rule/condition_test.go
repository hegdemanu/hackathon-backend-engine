package rule

import (
	"encoding/json"
	"strings"
	"testing"
)

func mustParse(t *testing.T, s string) *Condition {
	t.Helper()
	c, err := ParseCondition(json.RawMessage(s))
	if err != nil {
		t.Fatalf("parse %s: %v", s, err)
	}
	return c
}

func TestParseConditionErrors(t *testing.T) {
	tests := []struct {
		name, cond, want string
	}{
		{"unknown operator", `{"left":{"price":{}},"op":"between","right":{"value":1}}`, `unknown operator "between"`},
		{"unknown operand", `{"left":{"vibes":{}},"op":"gt","right":{"value":1}}`, `condition.left: unknown operand "vibes"`},
		{"missing right", `{"left":{"price":{}},"op":"gt"}`, `missing "right"`},
		{"bad interval", `{"left":{"indicator":{"name":"rsi","interval":"13min","time_period":14}},"op":"lt","right":{"value":30}}`, `unsupported interval "13min"`},
		{"daily-only indicator on stream", `{"left":{"indicator":{"name":"adx","interval":"5min"}},"op":"lt","right":{"value":30}}`, `not available on intraday`},
		{"empty all", `{"all":[]}`, `at least one condition`},
		{"nested path", `{"all":[{"any":[{"left":{"price":{}},"op":"gt","right":{}}]}]}`, `condition.all[0].any[0].right`},
		{"extra key", `{"left":{"price":{}},"op":"gt","right":{"value":1},"x":1}`, `unknown key "x"`},
		{"all with siblings", `{"all":[{"left":{"price":{}},"op":"gt","right":{"value":1}}],"op":"gt"}`, `must be the only key`},
		{"price with params", `{"left":{"price":{"x":1}},"op":"gt","right":{"value":1}}`, `takes no parameters`},
		{"short field", `{"left":{"field":"earnings"},"op":"gt","right":{"value":1}}`, `needs an endpoint and a path`},
		{"not an object", `[1]`, `must be an object`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ParseCondition(json.RawMessage(tt.cond))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want it to contain %q", err, tt.want)
			}
		})
	}
}

func TestParseConditionDepthLimit(t *testing.T) {
	cond := `{"left":{"price":{}},"op":"gt","right":{"value":1}}`
	for i := 0; i <= maxDepth+1; i++ {
		cond = `{"all":[` + cond + `]}`
	}
	if _, err := ParseCondition(json.RawMessage(cond)); err == nil || !strings.Contains(err.Error(), "nested deeper") {
		t.Fatalf("error = %v, want depth limit", err)
	}
}

func TestOperators(t *testing.T) {
	tests := []struct {
		op        string
		prev, cur float64 // price; the right side is 10
		noPrev    bool
		want      bool
	}{
		{op: "gt", cur: 11, want: true},
		{op: "gt", cur: 10, want: false},
		{op: "gte", cur: 10, want: true},
		{op: "lt", cur: 9, want: true},
		{op: "lte", cur: 10, want: true},
		{op: "crosses_above", prev: 9, cur: 11, want: true},
		{op: "crosses_above", prev: 10, cur: 11, want: true}, // previous left <= right
		{op: "crosses_above", prev: 11, cur: 12, want: false},
		{op: "crosses_above", noPrev: true, cur: 11, want: false},
		{op: "crosses_below", prev: 11, cur: 9, want: true},
		{op: "crosses_below", prev: 10, cur: 9, want: true},
		{op: "crosses_below", prev: 9, cur: 8, want: false},
		{op: "crosses_below", noPrev: true, cur: 9, want: false},
	}
	for _, tt := range tests {
		c := mustParse(t, `{"left":{"price":{}},"op":"`+tt.op+`","right":{"value":10}}`)
		var prev Snapshot
		if !tt.noPrev {
			prev = MapSnapshot{PriceKey: tt.prev}
		}
		if got := c.Evaluate(MapSnapshot{PriceKey: tt.cur}, prev, nil); got != tt.want {
			t.Errorf("%s prev=%v cur=%v noPrev=%v: got %v, want %v", tt.op, tt.prev, tt.cur, tt.noPrev, got, tt.want)
		}
	}
}

func TestEvaluateMissingValueIsFalse(t *testing.T) {
	c := mustParse(t, `{"any":[{"left":{"field":"earnings.earnings.0.surprise_prc"},"op":"gt","right":{"value":0}},
		{"left":{"field":"earnings.earnings.0.surprise_prc"},"op":"lte","right":{"value":0}}]}`)
	if c.Evaluate(MapSnapshot{PriceKey: 1}, nil, nil) {
		t.Fatal("a comparison with a missing field must be false either way")
	}
}

func TestEvaluateRecordsValues(t *testing.T) {
	c := mustParse(t, `{"all":[{"left":{"price":{}},"op":"gt","right":{"indicator":{"name":"sma","interval":"1day","time_period":20}}},
		{"left":{"price":{}},"op":"lt","right":{"value":100}}]}`)
	sma := c.All[0].Right.Key()
	values := map[string]float64{}
	if !c.Evaluate(MapSnapshot{PriceKey: 50, sma: 40}, nil, values) {
		t.Fatal("want true")
	}
	if values[PriceKey] != 50 || values[sma] != 40 || len(values) != 2 {
		t.Fatalf("values = %v", values)
	}
}

func TestIndicatorKeyIsCanonical(t *testing.T) {
	a := mustParse(t, `{"left":{"indicator":{"name":"rsi","interval":"5min","time_period":14,"series_type":"close"}},"op":"lt","right":{"value":1}}`)
	b := mustParse(t, `{"left":{"indicator":{"series_type":"close","time_period":14,"interval":"5min","name":"RSI"}},"op":"lt","right":{"value":1}}`)
	if a.Left.Key() != b.Left.Key() {
		t.Fatalf("keys differ: %q vs %q", a.Left.Key(), b.Left.Key())
	}
}

func TestPriceThreshold(t *testing.T) {
	tests := []struct {
		cond string
		want float64
		ok   bool
	}{
		{`{"left":{"price":{}},"op":"gt","right":{"value":5}}`, 5, true},
		{`{"left":{"value":7},"op":"crosses_below","right":{"price":{}}}`, 7, true},
		{`{"left":{"price":{}},"op":"gt","right":{"indicator":{"name":"sma","interval":"1min","time_period":5}}}`, 0, false},
		{`{"all":[{"left":{"price":{}},"op":"gt","right":{"value":5}}]}`, 0, false},
	}
	for _, tt := range tests {
		got, ok := mustParse(t, tt.cond).PriceThreshold()
		if got != tt.want || ok != tt.ok {
			t.Errorf("%s: got %v %v, want %v %v", tt.cond, got, ok, tt.want, tt.ok)
		}
	}
}
