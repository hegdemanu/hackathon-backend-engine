package stream

import (
	"testing"
	"time"
)

func TestLiveTickUsesProviderTime(t *testing.T) {
	minute := time.Date(2026, 12, 12, 10, 4, 0, 0, time.UTC)
	received := minute.Add(36 * time.Second)
	got := liveTick(wsMessage{Symbol: "BTC/USD", Price: 1, Timestamp: float64(minute.Unix())}, received)
	if !got.Time.Equal(minute) || !got.Received.Equal(received) {
		t.Fatalf("tick time %s received %s, want provider time %s and arrival %s", got.Time, got.Received, minute, received)
	}
	got = liveTick(wsMessage{Symbol: "BTC/USD", Price: 1}, received)
	if !got.Time.Equal(received) {
		t.Fatalf("tick time = %s, want arrival %s without a provider timestamp", got.Time, received)
	}
}
