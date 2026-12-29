// Package config provides configuration options for cloudemu services.
package config

import (
	"context"
	"sync"
	"time"
)

// Clock provides time operations, enabling deterministic testing.
type Clock interface {
	Now() time.Time
	Since(t time.Time) time.Duration
	After(d time.Duration) <-chan time.Time
}

// RealClock uses the real system clock.
type RealClock struct{}

// Now returns the current time.
func (RealClock) Now() time.Time { return time.Now() }

// Since returns the time elapsed since t.
func (RealClock) Since(t time.Time) time.Duration { return time.Since(t) }

// After waits for the duration to elapse and then sends the current time on the returned channel.
func (RealClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// FakeClock is a deterministic clock for testing.
type FakeClock struct {
	mu  sync.Mutex
	now time.Time
}

// NewFakeClock creates a FakeClock set to the given time.
func NewFakeClock(t time.Time) *FakeClock {
	return &FakeClock{now: t}
}

// Now returns the fake current time.
func (c *FakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.now
}

// Since returns the duration since t based on the fake clock.
func (c *FakeClock) Since(t time.Time) time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.now.Sub(t)
}

// After returns a channel that receives the fake time immediately.
func (c *FakeClock) After(_ time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)

	c.mu.Lock()
	ch <- c.now
	c.mu.Unlock()

	return ch
}

// Advance moves the fake clock forward by the given duration.
func (c *FakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.now = c.now.Add(d)
}

// Set sets the fake clock to a specific time.
func (c *FakeClock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.now = t
}

// Tickable is a service that does time-driven work, such as evaluating alarms
// that are due. The serve binary calls Tick on a background interval, with a
// ctx that carries the tick's write scope and ends on shutdown. Library mode
// never calls it, so tests stay deterministic and call Tick directly with a
// FakeClock time. Tick reports whether any state changed.
type Tickable interface {
	Tick(ctx context.Context, now time.Time) bool
}

// The phases of one background tick, in the order they run.
const (
	// TickPhaseProduce is for services that publish metrics and settle their
	// own work. It is the phase of a Tickable that is no TickPhaser.
	TickPhaseProduce = iota
	// TickPhaseMonitor is for the monitoring services: their alarms see the
	// metrics the first phase just published.
	TickPhaseMonitor
	// TickPhaseSettle is for services that act on the result of the others.
	TickPhaseSettle
	// TickPhaseRecord is for services that record what all others changed.
	TickPhaseRecord
)

// TickPhaser is a Tickable that runs in a later phase of the tick than the
// first. Services of one phase run in no promised order.
type TickPhaser interface {
	TickPhase() int
}
