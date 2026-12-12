package twelvedata

import (
	"context"
	"testing"
	"time"

	"github.com/hegdemanu/hackathon-backend/internal/clock"
)

// blocked is how long a test waits to see that Acquire does not return.
const blocked = 10 * time.Millisecond

// stoppedClock never moves on its own, so a wait for the next minute blocks.
type stoppedClock struct{ now time.Time }

func (c *stoppedClock) Now() time.Time                       { return c.now }
func (c *stoppedClock) After(time.Duration) <-chan time.Time { return nil }

func newTestLimiter(t *testing.T, perMinute, reserved int, clk clock.Clock) *Limiter {
	t.Helper()
	l, err := NewLimiter(perMinute, reserved, clk)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func mustBlock(t *testing.T, ctx context.Context, l *Limiter, why string) {
	t.Helper()
	short, cancel := context.WithTimeout(ctx, blocked)
	defer cancel()
	if err := l.Acquire(short); err == nil {
		t.Fatal(why)
	}
}

func TestLimiterSpendsBudgetPerMinute(t *testing.T) {
	clk := &stoppedClock{now: time.Date(2026, 12, 12, 10, 0, 30, 0, time.UTC)}
	l := newTestLimiter(t, 3, 0, clk)
	ctx := context.Background()
	for range 3 {
		if err := l.Acquire(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if l.Used() != 3 {
		t.Fatalf("used = %d, want 3", l.Used())
	}
	mustBlock(t, ctx, l, "a fourth credit in the same minute must wait")
	clk.now = clk.now.Add(30 * time.Second) // next minute
	if err := l.Acquire(ctx); err != nil {
		t.Fatalf("new minute: %v", err)
	}
}

func TestLimiterExhaustWaitsForNextMinute(t *testing.T) {
	clk := &stoppedClock{now: time.Date(2026, 12, 12, 10, 0, 1, 0, time.UTC)}
	l := newTestLimiter(t, 610, 0, clk)
	l.Exhaust() // the API answered 429
	mustBlock(t, context.Background(), l, "after a 429 the limiter must wait for the next minute")
}

func TestLimiterKeepsReserveForInteractive(t *testing.T) {
	clk := &stoppedClock{now: time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)}
	const perMinute, reserved = 5, 2
	l := newTestLimiter(t, perMinute, reserved, clk)
	bg := WithPriority(context.Background(), Background)
	for range perMinute - reserved {
		if err := l.Acquire(bg); err != nil {
			t.Fatal(err)
		}
	}
	mustBlock(t, bg, l, "background work must leave the reserve")
	for range reserved {
		if err := l.Acquire(context.Background()); err != nil {
			t.Fatalf("interactive call blocked by background work: %v", err)
		}
	}
	mustBlock(t, context.Background(), l, "nobody may spend past the budget")
}

func TestNewLimiterRejectsReserveAboveBudget(t *testing.T) {
	if _, err := NewLimiter(10, 10, clock.System{}); err == nil {
		t.Fatal("a reserve equal to the budget leaves background work nothing")
	}
}
