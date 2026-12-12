//go:build integration

package indicator_test

import (
	"context"
	"math"
	"os"
	"strconv"
	"testing"

	"github.com/hegdemanu/hackathon-backend/app/indicator"
	"github.com/hegdemanu/hackathon-backend/internal/clock"
	"github.com/hegdemanu/hackathon-backend/internal/twelvedata"
)

// Level 4 asks for stream indicators within 0.5% of the API on the same
// candles. Run with: TWELVEDATA_API_KEY=... go test -tags integration ./app/indicator/
const (
	maxDiffPercent = 0.5
	warmupCandles  = 500 // what the stream warms up with
	apiCredits     = 100
)

func TestIndicatorsMatchAPI(t *testing.T) {
	key := os.Getenv("TWELVEDATA_API_KEY")
	if key == "" {
		t.Skip("TWELVEDATA_API_KEY is not set")
	}
	limiter, err := twelvedata.NewLimiter(apiCredits, 0, clock.System{})
	if err != nil {
		t.Fatal(err)
	}
	client := twelvedata.NewClient("https://api.twelvedata.com", key, limiter, clock.System{})
	ctx := context.Background()
	cases := []struct {
		name   indicator.Name
		output string
		params map[string]int
	}{
		{indicator.SMA, "", map[string]int{indicator.ParamTimePeriod: 20}},
		{indicator.EMA, "", map[string]int{indicator.ParamTimePeriod: 20}},
		{indicator.RSI, "", map[string]int{indicator.ParamTimePeriod: 14}},
		{indicator.ROC, "", map[string]int{indicator.ParamTimePeriod: 10}},
		{indicator.MACD, indicator.OutputMACD, nil},
		{indicator.MACD, indicator.OutputMACDSignal, nil},
		{indicator.BBands, indicator.OutputUpperBand, map[string]int{indicator.ParamTimePeriod: 20}},
	}
	for _, sym := range []string{"BTC/USD", "EUR/USD"} {
		for _, interval := range []string{"1min", "5min", "1h"} {
			bars, err := client.Bars(ctx, sym, interval, warmupCandles)
			if err != nil {
				t.Fatal(err)
			}
			bars = bars[:len(bars)-1] // the last candle is still open
			last := bars[len(bars)-1].Start.Format("2006-01-02 15:04:05")
			for _, c := range cases {
				calc := indicator.New(c.name, indicator.Spec{Output: c.output, Param: func(n string, def int) int {
					if v, ok := c.params[n]; ok {
						return v
					}
					return def
				}})
				for _, b := range bars {
					calc.Update(b.Close)
				}
				ours, ok := calc.Value()
				if !ok {
					t.Fatalf("%s %s %s: not ready after %d candles", sym, interval, c.name, len(bars))
				}
				params := map[string]string{"timezone": "UTC"}
				for k, v := range c.params {
					params[k] = strconv.Itoa(v)
				}
				api, err := client.Indicator(ctx, string(c.name), sym, interval, c.output, params, 3)
				if err != nil {
					t.Fatal(err)
				}
				ref, found := api[last]
				if !found {
					t.Fatalf("%s %s %s: API has no value at %s", sym, interval, c.name, last)
				}
				if diff := math.Abs(ours-ref) / math.Abs(ref) * 100; diff > maxDiffPercent {
					t.Errorf("%s %s %s %s: ours %v, API %v, %.4f%% apart", sym, interval, c.name, c.output, ours, ref, diff)
				}
			}
		}
	}
}
