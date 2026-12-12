package twelvedata

import (
	"context"
	"testing"
	"time"
)

func TestLimiterSpendsBudgetPerMinute(t *testing.T) {
	now := time.Date(2026, 12, 12, 10, 0, 30, 0, time.UTC)
	l := NewLimiter(3)
	l.now = func() time.Time { return now }
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if err := l.Acquire(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if l.Used() != 3 {
		t.Fatalf("used = %d, want 3", l.Used())
	}
	short, cancel := context.WithTimeout(ctx, 10*time.Millisecond)
	defer cancel()
	if err := l.Acquire(short); err == nil {
		t.Fatal("a fourth credit in the same minute must wait")
	}
	now = now.Add(30 * time.Second) // next minute
	if err := l.Acquire(ctx); err != nil {
		t.Fatalf("new minute: %v", err)
	}
}

func TestLimiterExhaustWaitsForNextMinute(t *testing.T) {
	now := time.Date(2026, 12, 12, 10, 0, 1, 0, time.UTC)
	l := NewLimiter(610)
	l.now = func() time.Time { return now }
	l.Exhaust() // the API answered 429
	short, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if err := l.Acquire(short); err == nil {
		t.Fatal("after a 429 the limiter must wait for the next minute")
	}
}
