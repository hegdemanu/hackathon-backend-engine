package daily

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/hegdemanu/hackathon-backend/app/rule"
	"github.com/hegdemanu/hackathon-backend/internal/apperr"
	"github.com/hegdemanu/hackathon-backend/internal/twelvedata"
)

// fixture serves the public eval candles, captured from Twelve Data.
type fixture struct {
	Candles map[string][]struct {
		Date  string  `json:"date"`
		Close float64 `json:"close"`
		RSI   float64 `json:"rsi_14"`
		SMA   float64 `json:"sma_20"`
	} `json:"candles"`
	Earnings map[string]any `json:"earnings"`
}

func (f *fixture) TimeSeries(_ context.Context, symbol, _ string, size int) (*twelvedata.Series, error) {
	rows, ok := f.Candles[symbol]
	if !ok {
		return nil, fmt.Errorf("no fixture for %s", symbol)
	}
	s := &twelvedata.Series{}
	if !strings.Contains(symbol, "/") {
		s.Timezone = "America/New_York"
	}
	for _, r := range rows {
		s.Candles = append(s.Candles, twelvedata.Candle{Date: r.Date, Close: r.Close})
	}
	if len(s.Candles) > size {
		s.Candles = s.Candles[len(s.Candles)-size:]
	}
	return s, nil
}

func (f *fixture) Indicator(_ context.Context, name, symbol, _, _ string, params map[string]string, _ int) (map[string]float64, error) {
	out := map[string]float64{}
	for _, r := range f.Candles[symbol] {
		switch {
		case name == "rsi" && params["time_period"] == "14":
			out[r.Date] = r.RSI
		case name == "sma" && params["time_period"] == "20":
			out[r.Date] = r.SMA
		default:
			return nil, fmt.Errorf("no fixture for %s %v", name, params)
		}
	}
	return out, nil
}

func (f *fixture) Fundamentals(_ context.Context, endpoint, symbol string) (any, error) {
	if endpoint != "earnings" {
		return nil, nil
	}
	return f.Earnings[symbol], nil
}

func TestPublicDailyCases(t *testing.T) {
	var fx fixture
	readJSON(t, "testdata/public_candles.json", &fx)
	var cases struct {
		Daily        []evalCase `json:"daily"`
		Fundamentals []evalCase `json:"fundamentals"`
	}
	readJSON(t, "testdata/public_cases.json", &cases)

	loader := NewLoader(&fx)
	loader.now = func() time.Time { return time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC) }
	svc := NewService(loader)
	for _, c := range append(cases.Daily, cases.Fundamentals...) {
		t.Run(c.ID, func(t *testing.T) {
			r, err := rule.Parse("u", bytes.NewReader(c.Rule))
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			for _, s := range r.Symbols {
				if _, ok := fx.Candles[s]; !ok {
					t.Skipf("no candles for %s in the fixture", s)
				}
			}
			alerts, err := svc.Backtest(context.Background(), r, c.Days)
			if err != nil {
				t.Fatalf("run: %v", err)
			}
			var got, want []string
			for _, a := range alerts {
				got = append(got, a.Symbol+" "+a.TriggeredAt)
			}
			for _, e := range c.Expected {
				want = append(want, e.Symbol+" "+e.Date)
			}
			sort.Strings(got)
			sort.Strings(want)
			if strings.Join(got, ",") != strings.Join(want, ",") {
				t.Errorf("got %v, want %v", got, want)
			}
		})
	}
}

type evalCase struct {
	ID       string          `json:"id"`
	Rule     json.RawMessage `json:"rule"`
	Days     int             `json:"days"`
	Expected []struct {
		Symbol string `json:"symbol"`
		Date   string `json:"date"`
	} `json:"expected"`
}

func readJSON(t *testing.T, path string, v any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, v); err != nil {
		t.Fatal(err)
	}
}

func TestFieldValueReadsBothResponseShapes(t *testing.T) {
	var statistics, earnings any
	if err := json.Unmarshal([]byte(`{"meta":{},"statistics":{"valuations_metrics":{"trailing_pe":24.5}}}`), &statistics); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`{"meta":{},"earnings":[{"surprise_prc":3.2}]}`), &earnings); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		field string
		doc   any
		want  float64
	}{
		{"statistics.valuations_metrics.trailing_pe", statistics, 24.5},
		{"statistics.statistics.valuations_metrics.trailing_pe", statistics, 24.5},
		{"earnings.earnings.0.surprise_prc", earnings, 3.2},
	}
	for _, c := range cases {
		cond, err := rule.ParseCondition(json.RawMessage(`{"left":{"field":"` + c.field + `"},"op":"gt","right":{"value":0}}`))
		if err != nil {
			t.Fatal(err)
		}
		var field rule.Field
		cond.Operands(func(op rule.Operand) {
			if f, ok := op.(rule.Field); ok {
				field = f
			}
		})
		if got, ok := fieldValue(c.doc, field); !ok || got != c.want {
			t.Errorf("%s = %v, %v; want %v", c.field, got, ok, c.want)
		}
	}
}

// A backtest replays the rule as if created when the window opens: a
// condition that holds all along fires once, on the window's first day,
// as a new live rule fires on its first evaluation.
func TestBacktestFiresOnFirstDayWhenAlreadyTrue(t *testing.T) {
	var fx fixture
	readJSON(t, "testdata/public_candles.json", &fx)
	loader := NewLoader(&fx)
	loader.now = func() time.Time { return time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC) }
	var sym string
	for s := range fx.Candles {
		sym = s
		break
	}
	r, err := rule.Parse("u", strings.NewReader(`{"symbols":["`+sym+`"],"condition":{"left":{"price":{}},"op":"gt","right":{"value":0}}}`))
	if err != nil {
		t.Fatal(err)
	}
	alerts, err := NewService(loader).Backtest(context.Background(), r, DefaultBacktestDays)
	if err != nil {
		t.Fatal(err)
	}
	if len(alerts) != 1 {
		t.Fatalf("alerts = %+v, want one on the first day of the window", alerts)
	}
}

func TestBacktestRejectsEvalSymbols(t *testing.T) {
	r, err := rule.Parse("u", strings.NewReader(`{"symbols":["EVAL:DEMO"],"condition":{"left":{"price":{}},"op":"gt","right":{"value":0}}}`))
	if err != nil {
		t.Fatal(err)
	}
	_, err = NewService(nil).Backtest(context.Background(), r, DefaultBacktestDays)
	if apperr.KindOf(err) != apperr.KindInvalid || !strings.Contains(err.Error(), "no daily history") {
		t.Fatalf("error = %v, want a 400 explaining EVAL symbols have no history", err)
	}
}
