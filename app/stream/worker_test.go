package stream

import (
	"testing"
	"time"
)

// The provider's timestamp is the minute of the price; the moment of the
// price is its arrival, which becomes the tick's time and triggered_at.
func TestLiveTickUsesArrivalTimeAndProviderMinute(t *testing.T) {
	minute := time.Date(2026, 12, 12, 10, 4, 0, 0, time.UTC)
	received := minute.Add(36 * time.Second)
	got := liveTick(wsMessage{Symbol: "BTC/USD", Price: 1, Timestamp: float64(minute.Unix())}, received)
	if !got.Time.Equal(received) || !got.Minute.Equal(minute) || !got.candleTime().Equal(minute) {
		t.Fatalf("tick time %s minute %s, want arrival %s and minute %s", got.Time, got.Minute, received, minute)
	}
	got = liveTick(wsMessage{Symbol: "BTC/USD", Price: 1}, received)
	if !got.Time.Equal(received) || !got.Minute.IsZero() || !got.candleTime().Equal(received) {
		t.Fatalf("without a provider timestamp: time %s minute %s, want arrival and no minute", got.Time, got.Minute)
	}
}
