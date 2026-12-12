package indicator

import (
	"math"
	"strconv"
	"testing"
)

func spec(params map[string]int, output string) Spec {
	p := make(map[string]string, len(params))
	for k, v := range params {
		p[k] = strconv.Itoa(v)
	}
	return Spec{Output: output, Params: p}
}

func feed(c Calculator, closes ...float64) (float64, bool) {
	for _, v := range closes {
		c.Update(v)
	}
	return c.Value()
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestSMA(t *testing.T) {
	c := New(SMA, spec(map[string]int{ParamTimePeriod: 3}, ""))
	if _, ok := feed(c, 1, 2); ok {
		t.Fatal("not ready before time_period closes")
	}
	if v, _ := feed(c, 3); !near(v, 2) {
		t.Fatalf("sma = %v, want 2", v)
	}
	if v, _ := feed(c, 10); !near(v, 5) {
		t.Fatalf("sma = %v, want 5", v)
	}
}

func TestEMASeedsWithSMA(t *testing.T) {
	c := New(EMA, spec(map[string]int{ParamTimePeriod: 3}, ""))
	if v, _ := feed(c, 1, 2, 3); !near(v, 2) {
		t.Fatalf("seed = %v, want 2", v)
	}
	if v, _ := feed(c, 6); !near(v, 4) { // 2 + 0.5*(6-2)
		t.Fatalf("ema = %v, want 4", v)
	}
}

func TestRSI(t *testing.T) {
	c := New(RSI, spec(map[string]int{ParamTimePeriod: 2}, ""))
	if _, ok := feed(c, 1, 2); ok {
		t.Fatal("needs time_period changes")
	}
	// changes +1, -1: avg gain 0.5, avg loss 0.5 -> 50
	if v, _ := feed(c, 1); !near(v, 50) {
		t.Fatalf("rsi = %v, want 50", v)
	}
	// Wilder: gain (0.5*1+2)/2 = 1.25, loss 0.5*1/2 = 0.25 -> 100-100/6
	if v, _ := feed(c, 3); !near(v, 100-100.0/6) {
		t.Fatalf("rsi = %v", v)
	}
}

func TestROC(t *testing.T) {
	c := New(ROC, spec(map[string]int{ParamTimePeriod: 2}, ""))
	if v, ok := feed(c, 100, 105, 110); !ok || !near(v, 10) {
		t.Fatalf("roc = %v %v, want 10", v, ok)
	}
}

func TestMACDAndBBandsOutputs(t *testing.T) {
	closes := []float64{1, 2, 3, 4, 5, 6, 7, 8}
	line, _ := feed(New(MACD, spec(map[string]int{ParamFastPeriod: 2, ParamSlowPeriod: 3, ParamSignalPeriod: 2}, "")), closes...)
	sig, _ := feed(New(MACD, spec(map[string]int{ParamFastPeriod: 2, ParamSlowPeriod: 3, ParamSignalPeriod: 2}, OutputMACDSignal)), closes...)
	hist, _ := feed(New(MACD, spec(map[string]int{ParamFastPeriod: 2, ParamSlowPeriod: 3, ParamSignalPeriod: 2}, OutputMACDHist)), closes...)
	if !near(hist, line-sig) {
		t.Fatalf("hist %v != macd %v - signal %v", hist, line, sig)
	}
	p := map[string]int{ParamTimePeriod: 4, ParamSD: 2}
	mid, _ := feed(New(BBands, spec(p, OutputMiddleBand)), 2, 4, 4, 6)
	up, _ := feed(New(BBands, spec(p, OutputUpperBand)), 2, 4, 4, 6)
	if first, _ := feed(New(BBands, spec(p, DefaultOutput(BBands))), 2, 4, 4, 6); first != up {
		t.Fatalf("bbands without output = %v, want the upper band %v, the first line", first, up)
	}
	if DefaultOutput(MACD) != OutputMACD || DefaultOutput(SMA) != "" {
		t.Fatalf("default outputs: macd %q, sma %q", DefaultOutput(MACD), DefaultOutput(SMA))
	}
	lo, _ := feed(New(BBands, spec(p, OutputLowerBand)), 2, 4, 4, 6)
	sd := math.Sqrt(2) // population sd of 2,4,4,6
	if !near(mid, 4) || !near(up, 4+2*sd) || !near(lo, 4-2*sd) {
		t.Fatalf("bbands = %v %v %v", lo, mid, up)
	}
}

func TestValidate(t *testing.T) {
	cases := []struct {
		name    string
		ind     Name
		params  map[string]string
		output  string
		wantErr bool
	}{
		{"defaults", RSI, nil, "", false},
		{"fractional sd", BBands, map[string]string{ParamSD: "2.5"}, OutputUpperBand, false},
		{"default ma_type in any case", BBands, map[string]string{ParamMAType: "SMA"}, "", false},
		{"close series", SMA, map[string]string{ParamSeriesType: "close"}, "", false},
		{"other ma_type", BBands, map[string]string{ParamMAType: "EMA"}, "", true},
		{"open series", EMA, map[string]string{ParamSeriesType: "open"}, "", true},
		{"unknown parameter", RSI, map[string]string{"fast_period": "3"}, "", true},
		{"zero period", SMA, map[string]string{ParamTimePeriod: "0"}, "", true},
		{"fractional period", SMA, map[string]string{ParamTimePeriod: "2.5"}, "", true},
		{"period too long", EMA, map[string]string{ParamTimePeriod: "201"}, "", true},
		{"negative sd", BBands, map[string]string{ParamSD: "-1"}, "", true},
		{"unknown output", MACD, nil, OutputUpperBand, true},
		{"not a stream indicator", Name("adx"), nil, "", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := Validate(c.ind, Spec{Output: c.output, Params: c.params})
			if (err != nil) != c.wantErr {
				t.Fatalf("Validate = %v, want error %v", err, c.wantErr)
			}
		})
	}
}

func TestBBandsFractionalSD(t *testing.T) {
	s := Spec{Output: OutputUpperBand, Params: map[string]string{ParamTimePeriod: "4", ParamSD: "1.5"}}
	if v, _ := feed(New(BBands, s), 2, 4, 4, 6); !near(v, 4+1.5*math.Sqrt(2)) {
		t.Fatalf("upper band = %v, want sd 1.5 honoured", v)
	}
}

// emaSeries is a batch EMA seeded with the SMA of closes[from-n+1 : from+1],
// as TA-Lib computes it; values before from are NaN.
func emaSeries(closes []float64, n, from int) []float64 {
	out := make([]float64, len(closes))
	for i := range out {
		out[i] = math.NaN()
	}
	var seed float64
	for _, c := range closes[from-n+1 : from+1] {
		seed += c
	}
	out[from] = seed / float64(n)
	k := 2 / float64(n+1)
	for i := from + 1; i < len(closes); i++ {
		out[i] = out[i-1] + k*(closes[i]-out[i-1])
	}
	return out
}

// TestMACDMatchesTALibFromTheFirstValue checks the alignment that matters
// without warm-up history (EVAL symbols): both EMAs start on the slow one's
// first candle, and the signal is seeded with the SMA of the first lines.
func TestMACDMatchesTALibFromTheFirstValue(t *testing.T) {
	const fast, slow, signal = 3, 6, 4
	closes := []float64{10, 14, 11, 9, 15, 12, 16, 21, 17, 19, 25, 21, 18, 23, 28, 24}
	fastEMA := emaSeries(closes, fast, slow-1)
	slowEMA := emaSeries(closes, slow, slow-1)
	lines := make([]float64, len(closes))
	for i := range closes {
		lines[i] = fastEMA[i] - slowEMA[i]
	}
	firstSignal := slow - 1 + signal - 1
	sig := emaSeries(lines, signal, firstSignal)

	p := map[string]int{ParamFastPeriod: fast, ParamSlowPeriod: slow, ParamSignalPeriod: signal}
	line, sigCalc := New(MACD, spec(p, OutputMACD)), New(MACD, spec(p, OutputMACDSignal))
	for i, c := range closes {
		line.Update(c)
		sigCalc.Update(c)
		gotLine, ready := line.Value()
		gotSig, _ := sigCalc.Value()
		if ready != (i >= firstSignal) {
			t.Fatalf("candle %d: ready = %v", i, ready)
		}
		if ready && (!near(gotLine, lines[i]) || !near(gotSig, sig[i])) {
			t.Fatalf("candle %d: macd %v signal %v, want %v %v", i, gotLine, gotSig, lines[i], sig[i])
		}
	}
}
