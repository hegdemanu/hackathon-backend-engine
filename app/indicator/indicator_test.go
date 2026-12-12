package indicator

import (
	"math"
	"testing"
)

func spec(params map[string]int, output string) Spec {
	return Spec{Output: output, Param: func(name string, def int) int {
		if v, ok := params[name]; ok {
			return v
		}
		return def
	}}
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
	mid, _ := feed(New(BBands, spec(p, "")), 2, 4, 4, 6)
	up, _ := feed(New(BBands, spec(p, OutputUpperBand)), 2, 4, 4, 6)
	lo, _ := feed(New(BBands, spec(p, OutputLowerBand)), 2, 4, 4, 6)
	sd := math.Sqrt(2) // population sd of 2,4,4,6
	if !near(mid, 4) || !near(up, 4+2*sd) || !near(lo, 4-2*sd) {
		t.Fatalf("bbands = %v %v %v", lo, mid, up)
	}
}
