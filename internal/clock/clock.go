// Package clock is the engine's source of time. Code that waits or expires
// things takes a Clock, so tests can run hours of schedule in milliseconds.
package clock

import (
	"sync"
	"time"
)

// Clock tells the time and waits.
type Clock interface {
	Now() time.Time
	After(d time.Duration) <-chan time.Time
}

// System is the wall clock.
type System struct{}

// Now returns the current time.
func (System) Now() time.Time { return time.Now() }

// After waits for d.
func (System) After(d time.Duration) <-chan time.Time { return time.After(d) }

// Fake is a manual clock for tests: After jumps the clock to the deadline at
// once, as if the wait had passed, so rate limits can be checked without
// sleeping. Safe for concurrent use.
type Fake struct {
	mu  sync.Mutex
	now time.Time
}

// NewFake returns a fake clock set to start.
func NewFake(start time.Time) *Fake { return &Fake{now: start} }

// Now returns the fake time.
func (f *Fake) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

// Set moves the clock to t; it never moves backwards.
func (f *Fake) Set(t time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if t.After(f.now) {
		f.now = t
	}
}

// After moves the clock to now+d and returns a channel that is ready.
func (f *Fake) After(d time.Duration) <-chan time.Time {
	f.Set(f.Now().Add(d))
	ch := make(chan time.Time, 1)
	ch <- f.Now()
	return ch
}
