package stream

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/hegdemanu/hackathon-backend/app/rule"
)

// liveTickAt is a live price for minute that arrives arrival after the
// minute starts; corrections arrive a minute or more after theirs.
func liveTickAt(minute time.Time, arrival time.Duration, price float64) Tick {
	at := minute.Add(arrival)
	return Tick{Symbol: "EUR/USD", Price: price, Time: at, Received: at, Minute: minute}
}

const liveSMACross = `{"symbols":["EUR/USD"],"condition":{"left":{"indicator":{"name":"sma","interval":"1min","time_period":2}},
	"op":"crosses_above","right":{"value":15}}}`

// An event for an older minute corrects that closed candle's close and its
// indicators, fires nothing itself, and makes no crossing on the next tick:
// indicators cross only on the tick that closes a candle.
func TestCorrectionUpdatesClosedCandleWithoutFiring(t *testing.T) {
	db := openDB(t, filepath.Join(t.TempDir(), "db"))
	svc := NewService(db, newAlerts(t, db))
	svc.RuleAdded(newRule(t, "cross", liveSMACross))
	st := svc.lookup("EUR/USD")

	for i, p := range []float64{10, 12, 14} { // candles 15:00 and 15:01 close at 10 and 12; 15:02 is open
		if svc.apply(liveTickAt(t0.Add(time.Duration(i)*time.Minute), time.Second, p)) {
			t.Fatalf("tick %d saved something, want nothing: sma(10,12) = 11 is below 15", i)
		}
	}
	// The provider corrects 15:01's close to 30: sma becomes (10+30)/2 = 20.
	if svc.apply(liveTickAt(t0.Add(time.Minute), 2*time.Minute+5*time.Second, 30)) {
		t.Fatal("a correction saved something, want no evaluation")
	}
	st.mu.Lock()
	sma, _ := st.value(smaKey)
	price, _ := st.value(rule.PriceKey)
	st.mu.Unlock()
	if sma != 20 || price != 14 {
		t.Fatalf("after correction sma %v price %v, want sma 20 and the latest price 14 kept", sma, price)
	}
	// The next tick in the open candle sees sma 20 before and after: no crossing.
	if svc.apply(liveTickAt(t0.Add(2*time.Minute), 10*time.Second, 15)) {
		t.Fatal("the tick after a correction fired a crossing the correction made")
	}
}

func TestCorrectionLeavesOpenAndLongerCandlesAlone(t *testing.T) {
	ss := newSeriesSet()
	ss.require(newRule(t, "r", liveSMA2))
	snap := mapSink{}
	ss.update(liveTickAt(t0, time.Second, 10), snap)
	if ss.correct(t0, 99) {
		t.Fatal("corrected the open candle")
	}
	ss.update(liveTickAt(t0.Add(time.Minute), time.Second, 11), snap)
	if !ss.correct(t0, 99) {
		t.Fatal("did not correct the closed 15:00 candle")
	}
	if got := closesOf(ss.byInterval[rule.Interval1Min]); len(got) != 1 || got[0] != 99 {
		t.Fatalf("history = %v, want [99]", got)
	}
}
