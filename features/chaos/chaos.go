// Package chaos lets tests deliberately fail or slow down CloudEmu services
// in controlled, time-bounded ways, so app code that handles cloud failure
// can be exercised without waiting for real cloud to misbehave.
//
// Typical usage:
//
//	engine := chaos.New(config.RealClock{})
//	defer engine.Stop()
//
//	// The engine sees every driver call of the provider, from Go and from
//	// an SDK behind the wire server alike.
//	cloud := cloudemu.NewAWS(config.WithInterceptors(engine))
//
//	// Inject a failure scenario
//	engine.Apply(chaos.ServiceOutage("storage", 5*time.Second))
//
//	// Storage calls now fail for 5s, then recover automatically
package chaos

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

// Effect is what a chaos scenario produces for a given call. Either field may
// be the zero value (no latency / no error). When both are zero, the call
// proceeds normally.
type Effect struct {
	Latency time.Duration
	Error   error
}

// Scenario describes a chaos pattern. It's queried by the engine on every
// driver call to decide what (if anything) should happen to it.
type Scenario interface {
	// EffectOn returns the effect to apply to c at this moment, or a zero
	// Effect if the scenario doesn't apply. It reads the call's labels
	// (Cloud, Service, Native, Operation) and must not change c.
	EffectOn(now time.Time, c *config.Call) Effect

	// Active returns true while the scenario is in its effective window.
	// Once Active returns false, the engine drops it.
	Active(now time.Time) bool
}

// Active is a handle returned by Apply that lets a caller cancel a scenario
// before its natural expiry.
type Active struct {
	engine *Engine
	info   Info
}

// Info returns what was applied.
func (a *Active) Info() Info { return a.info }

// Stop removes the scenario from the engine. Safe to call multiple times.
func (a *Active) Stop() {
	if a == nil || a.engine == nil {
		return
	}

	a.engine.Remove(a.info.ID)
}

// Engine is the registry and dispatcher of active scenarios. It is a
// config.Interceptor: pass it to a provider with config.WithInterceptors. One
// engine can serve several providers. It's safe for concurrent use.
type Engine struct {
	clock config.Clock

	mu       sync.RWMutex
	next     uint64
	active   map[uint64]Scenario
	recorded []Recorded
}

// maxRecorded bounds the recorded events, so a scenario that runs for days in
// serve does not grow without end. The older half is dropped at the limit.
const maxRecorded = 100_000

// Recorded captures one chaos event for post-test inspection.
type Recorded struct {
	When      time.Time
	Cloud     string
	Service   string
	Native    string
	Operation string
	Effect    Effect
}

// New returns an engine that takes time from clock: the scenario windows, the
// injected delays and the throttle rate. Pass the provider's clock, or a
// config.FakeClock for deterministic tests. clock is required; New panics
// without one.
func New(clock config.Clock) *Engine {
	if clock == nil {
		panic("chaos: New needs a clock, such as config.RealClock{}")
	}

	return &Engine{
		clock:  clock,
		active: make(map[uint64]Scenario),
	}
}

// clockBinder is implemented by scenarios whose active window is anchored to
// the engine clock. Apply binds them at registration time so that time-bounded
// scenarios start "now" on the engine's clock (including a FakeClock), rather
// than on wall-clock at construction.
type clockBinder interface {
	bind(clock config.Clock)
}

// Apply registers a scenario. The returned Active can be used to stop it
// before it expires.
func (e *Engine) Apply(s Scenario) *Active {
	if b, ok := s.(clockBinder); ok {
		b.bind(e.clock)
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	e.next++
	id := e.next
	e.active[id] = s

	return &Active{engine: e, info: infoOf(id, s)}
}

// Remove stops the scenario with the given Info.ID and reports whether it was
// still registered.
func (e *Engine) Remove(id uint64) bool {
	e.mu.Lock()
	defer e.mu.Unlock()

	_, ok := e.active[id]
	delete(e.active, id)

	return ok
}

// Active returns the scenarios in effect now, oldest first.
func (e *Engine) Active() []Info {
	now := e.clock.Now()

	e.mu.RLock()
	defer e.mu.RUnlock()

	out := make([]Info, 0, len(e.active))

	for _, id := range slices.Sorted(maps.Keys(e.active)) {
		if s := e.active[id]; s.Active(now) {
			out = append(out, infoOf(id, s))
		}
	}

	return out
}

// Stop removes every active scenario. Idiomatic to defer at test setup.
func (e *Engine) Stop() {
	e.mu.Lock()
	defer e.mu.Unlock()

	e.active = make(map[uint64]Scenario)
}

// Stage places the engine at the innermost stage, so recorders and metrics see
// the errors it injects.
func (*Engine) Stage() config.Stage { return config.StageFault }

// Intercept applies the active scenarios to one driver call: it waits out the
// added latency, then returns the injected error instead of calling the
// provider, or lets the call through. A method with no error result cannot
// fail, so chaos leaves it alone.
func (e *Engine) Intercept(ctx context.Context, c *config.Call, next func(context.Context) error) error {
	if !c.CanFail {
		return next(ctx)
	}

	eff := e.Check(c)

	if eff.Latency > 0 {
		if err := e.delay(ctx, eff.Latency); err != nil {
			return err
		}
	}

	if eff.Error != nil {
		return eff.Error
	}

	return next(ctx)
}

// delay waits d with the caller's write scope parked: the delay writes
// nothing, so it must not hold up a snapshot.
func (e *Engine) delay(ctx context.Context, d time.Duration) error {
	resume := snapshot.Park(ctx)
	defer resume()

	select {
	case <-e.clock.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Check returns the merged effect of every active scenario on c and records
// it. Intercept calls it for every driver call:
//   - latencies sum (worst case)
//   - the error of the scenario applied first wins
//
// Expired scenarios are dropped lazily here.
func (e *Engine) Check(c *config.Call) Effect {
	if e == nil {
		return Effect{}
	}

	now := e.clock.Now()

	e.mu.Lock()
	defer e.mu.Unlock()

	var merged Effect

	for _, id := range slices.Sorted(maps.Keys(e.active)) {
		s := e.active[id]
		if !s.Active(now) {
			delete(e.active, id)

			continue
		}

		eff := s.EffectOn(now, c)
		merged.Latency += eff.Latency

		if merged.Error == nil && eff.Error != nil {
			merged.Error = eff.Error
		}
	}

	if merged.Latency > 0 || merged.Error != nil {
		if len(e.recorded) == maxRecorded {
			e.recorded = slices.Clone(e.recorded[maxRecorded/2:])
		}

		e.recorded = append(e.recorded, Recorded{
			When: now, Cloud: c.Cloud, Service: c.Service, Native: c.Native, Operation: c.Operation, Effect: merged,
		})
	}

	return merged
}

// Recorded returns a snapshot of every chaos event the engine has seen since
// the last Reset, or the latest ones after 100,000. Useful for post-test
// assertions.
func (e *Engine) Recorded() []Recorded {
	e.mu.RLock()
	defer e.mu.RUnlock()

	out := make([]Recorded, len(e.recorded))
	copy(out, e.recorded)

	return out
}

// Reset clears the recorded events buffer. Active scenarios are untouched.
func (e *Engine) Reset() {
	e.mu.Lock()
	defer e.mu.Unlock()

	e.recorded = nil
}

// ErrChaosInjected is wrapped by the errors ServiceOutage and Throttle inject,
// so a test can tell a chaos failure from one of the provider with errors.Is.
var ErrChaosInjected = errors.New("chaos: injected failure")

// injectedError is a cloudemu error that is also ErrChaosInjected. Its text and
// code are those of the inner error, so it renders on the wire like one of the
// provider's own.
type injectedError struct{ err *cerrors.Error }

// injected returns the error a scenario injects for one call.
func injected(code cerrors.Code, msg string) error {
	return &injectedError{err: cerrors.New(code, msg)}
}

func (e *injectedError) Error() string { return e.err.Error() }

func (e *injectedError) Unwrap() error { return e.err }

func (*injectedError) Is(target error) bool { return target == ErrChaosInjected }
