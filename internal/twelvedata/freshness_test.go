package twelvedata

import (
	"testing"
	"time"
)

func TestExpiry(t *testing.T) {
	daily := map[string]string{paramSymbol: "AAPL", paramInterval: intervalDaily}
	intraday := map[string]string{paramSymbol: "EUR/USD", paramInterval: "5min"}
	fundamentals := map[string]string{paramSymbol: "AAPL"}
	at := func(s string) time.Time {
		t.Helper()
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	cases := []struct {
		name    string
		params  map[string]string
		fetched string
		want    string
	}{
		// 16:00 New York is 21:00 UTC in December.
		{"daily before the US close waits for it", daily, "2026-12-11T18:00:00Z", "2026-12-11T21:15:00Z"},
		{"daily after the US close waits for midnight UTC", daily, "2026-12-11T21:30:00Z", "2026-12-12T00:15:00Z"},
		{"daily just after a close waits for it to settle", daily, "2026-12-12T00:05:00Z", "2026-12-12T00:15:00Z"},
		{"daily never older than the cap", daily, "2026-12-12T01:00:00Z", "2026-12-12T07:00:00Z"},
		{"fundamentals stay under a day old", fundamentals, "2026-12-12T10:00:00Z", "2026-12-13T06:00:00Z"},
		{"intraday within a minute", intraday, "2026-12-12T10:00:00Z", "2026-12-12T10:01:00Z"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := expiry(c.params, at(c.fetched)); !got.Equal(at(c.want)) {
				t.Fatalf("expiry = %s, want %s", got.UTC().Format(time.RFC3339), c.want)
			}
		})
	}
}
