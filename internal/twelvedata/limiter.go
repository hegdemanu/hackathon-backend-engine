package twelvedata

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/hegdemanu/hackathon-backend/internal/clock"
	"github.com/hegdemanu/hackathon-backend/internal/obs"
)

// Limiter spends at most perMinute credits per wall-clock minute, which is
// how Twelve Data counts them. Background calls stop at perMinute-reserved,
// so the last reserved credits of every minute stay free for interactive
// calls. When the API answers 429 anyway, Exhaust makes every caller wait for
// the next minute instead of retrying at once.
type Limiter struct {
	perMinute int
	reserved  int
	clock     clock.Clock

	mu     sync.Mutex
	minute time.Time
	used   int
}

// NewLimiter returns a limiter for perMinute credits, reserved of them for
// interactive calls.
func NewLimiter(perMinute, reserved int, clk clock.Clock) (*Limiter, error) {
	if perMinute <= 0 || reserved < 0 || reserved >= perMinute {
		return nil, fmt.Errorf("credit limiter: need 0 <= reserved (%d) < per minute (%d)", reserved, perMinute)
	}
	return &Limiter{perMinute: perMinute, reserved: reserved, clock: clk}, nil
}

// Acquire blocks until one credit is available for ctx's priority or ctx ends.
func (l *Limiter) Acquire(ctx context.Context) error {
	p := priorityOf(ctx)
	limit := l.perMinute
	if p == Background {
		limit -= l.reserved
	}
	for waited := false; ; waited = true {
		wait, ok := l.take(limit)
		if ok {
			obs.CreditsSpent.WithLabelValues(p.String()).Inc()
			return nil
		}
		if !waited {
			obs.CreditWaits.WithLabelValues(p.String()).Inc()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-l.clock.After(wait):
		}
	}
}

// take spends a credit if fewer than limit are used this minute; otherwise
// it returns how long until the next minute.
func (l *Limiter) take(limit int) (time.Duration, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.clock.Now()
	m := now.Truncate(time.Minute)
	if !m.Equal(l.minute) {
		l.minute, l.used = m, 0
	}
	if l.used < limit {
		l.used++
		return 0, true
	}
	return m.Add(time.Minute).Sub(now), false
}

// Exhaust marks the current minute as used up.
func (l *Limiter) Exhaust() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.minute = l.clock.Now().Truncate(time.Minute)
	l.used = l.perMinute
}

// PerMinute is the whole budget per wall-clock minute.
func (l *Limiter) PerMinute() int { return l.perMinute }

// Used reports credits spent in the current minute.
func (l *Limiter) Used() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.clock.Now().Truncate(time.Minute).Equal(l.minute) {
		return 0
	}
	return l.used
}
