package stream

import (
	"testing"
	"time"
)

func TestLiveTickUsesArrivalTime(t *testing.T) {
	minute := time.Date(2026, 12, 12, 10, 4, 0, 0, time.UTC)
	received := minute.Add(36 * time.Second)
	got := liveTick(wsMessage{Symbol: "BTC/USD", Price: 1, Timestamp: float64(minute.Unix())}, received)
	if !got.Time.Equal(received) {
		t.Fatalf("tick time = %s, want arrival %s: provider timestamps are minute-rounded", got.Time, received)
	}
	ahead := received.Add(2 * time.Second)
	got = liveTick(wsMessage{Timestamp: float64(ahead.Unix())}, received)
	if !got.Time.Equal(ahead) {
		t.Fatalf("tick time = %s, want provider %s when it is later", got.Time, ahead)
	}
}
