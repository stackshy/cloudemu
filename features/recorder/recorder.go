package recorder

import (
	"context"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
)

// Recorder records driver calls for later assertion. It is a
// config.Interceptor: pass it to a provider with config.WithInterceptors. It
// keeps every call until Reset.
type Recorder struct {
	clock config.Clock

	mu    sync.RWMutex
	calls []Call
}

// New returns a recorder that takes timestamps and durations from clock. Pass
// the provider's clock. clock is required; New panics without one.
func New(clock config.Clock) *Recorder {
	if clock == nil {
		panic("recorder: New needs a clock, such as config.RealClock{}")
	}

	return &Recorder{clock: clock}
}

// Intercept records one driver call with the result the caller gets, errors
// injected further in included. The arguments are read before the call, so the
// record holds what the caller passed.
func (r *Recorder) Intercept(ctx context.Context, c *config.Call, next func(context.Context) error) error {
	start := r.clock.Now()
	input := c.Args()
	err := next(ctx)

	r.Record(&Call{
		Cloud:     c.Cloud,
		Service:   c.Service,
		Native:    c.Native,
		Operation: c.Operation,
		Input:     input,
		Output:    c.Result,
		Error:     err,
		Duration:  r.clock.Since(start),
	})

	return err
}

// Record adds a call, stamped with the time of the recorder's clock.
func (r *Recorder) Record(c *Call) {
	stamped := *c
	stamped.Timestamp = r.clock.Now()

	r.mu.Lock()
	defer r.mu.Unlock()

	r.calls = append(r.calls, stamped)
}

// Calls returns a copy of all recorded calls.
func (r *Recorder) Calls() []Call {
	r.mu.RLock()
	defer r.mu.RUnlock()

	result := make([]Call, len(r.calls))
	copy(result, r.calls)

	return result
}

// CallCount returns the total number of recorded calls.
func (r *Recorder) CallCount() int {
	r.mu.RLock()
	defer r.mu.RUnlock()

	return len(r.calls)
}

// CallsFor returns all calls matching the given service and operation.
func (r *Recorder) CallsFor(service, operation string) []Call {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var result []Call

	for _, c := range r.calls {
		if c.Service == service && c.Operation == operation {
			result = append(result, c)
		}
	}

	return result
}

// CallCountFor returns the number of calls matching the given service and operation.
func (r *Recorder) CallCountFor(service, operation string) int {
	return len(r.CallsFor(service, operation))
}

// Reset clears all recorded calls.
func (r *Recorder) Reset() {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.calls = nil
}

// LastCall returns the most recent call, or nil if none.
func (r *Recorder) LastCall() *Call {
	r.mu.RLock()
	defer r.mu.RUnlock()

	if len(r.calls) == 0 {
		return nil
	}

	c := r.calls[len(r.calls)-1]

	return &c
}
