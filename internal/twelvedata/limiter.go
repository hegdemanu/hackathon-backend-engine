package twelvedata

import (
	"context"
	"sync"
	"time"
)

// Limiter spends at most perMinute credits per wall-clock minute, which is
// how Twelve Data counts them. When the API answers 429 anyway, Exhaust
// makes every caller wait for the next minute instead of retrying at once.
type Limiter struct {
	mu        sync.Mutex
	perMinute int
	minute    time.Time
	used      int
	now       func() time.Time
}

// NewLimiter returns a limiter for perMinute credits.
func NewLimiter(perMinute int) *Limiter {
	return &Limiter{perMinute: perMinute, now: time.Now}
}

// Acquire blocks until one credit is available or ctx ends.
func (l *Limiter) Acquire(ctx context.Context) error {
	for {
		l.mu.Lock()
		now := l.now()
		m := now.Truncate(time.Minute)
		if !m.Equal(l.minute) {
			l.minute, l.used = m, 0
		}
		if l.used < l.perMinute {
			l.used++
			l.mu.Unlock()
			return nil
		}
		wait := m.Add(time.Minute).Sub(now)
		l.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}

// Exhaust marks the current minute as used up.
func (l *Limiter) Exhaust() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.minute = l.now().Truncate(time.Minute)
	l.used = l.perMinute
}

// Used reports credits spent in the current minute.
func (l *Limiter) Used() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.now().Truncate(time.Minute).Equal(l.minute) {
		return 0
	}
	return l.used
}
