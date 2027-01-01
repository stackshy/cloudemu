package snapshot

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Clock is the time source of the Gate. config.Clock has the same methods;
// serve passes the App's options clock. It is declared here so this package
// keeps importing only the standard library.
type Clock interface {
	Now() time.Time
	After(d time.Duration) <-chan time.Time
}

// Gate tracks the write scopes of a serve process. Every request, gRPC call,
// admin seed and background tick runs inside one, so a capture or an install
// can wait for one instant where no write is half done. A nil Gate is a no-op:
// the library has no Gate.
type Gate struct {
	clock Clock

	// scopes maps each live *scope to its scopeState. It is the only state of
	// the Gate and of its scopes, so a scope changes in one atomic step, and
	// scopes of different requests do not wait on each other.
	scopes sync.Map

	// paused is the running pause, or nil. A scope stores its own state before
	// it reads paused, and Pause stores paused before it reads the scopes, so
	// one of the two always sees the other. Pauses run one after the other.
	paused atomic.Pointer[pause]

	// ownedDone runs when the scope of an EnterOwned ended.
	ownedDone func()
}

// SetOwnedDone makes fn run each time the scope of an EnterOwned ends: nobody
// else sees the end of background work, which may have changed state after its
// request was over. Call it before the Gate is in use.
func (g *Gate) SetOwnedDone(fn func()) { g.ownedDone = fn }

// pause is one Pause call.
type pause struct {
	over    chan struct{} // closed when writers may run again
	retired chan struct{} // closed by Retire
	changed chan struct{} // signaled when a scope stopped running
}

// signal tells Pause that a scope stopped running. It is a no-op without a
// pause.
func (p *pause) signal() {
	if p == nil {
		return
	}

	select {
	case p.changed <- struct{}{}:
	default:
	}
}

// scopeState is what a live scope is doing. A scope that ended has none.
type scopeState bool

const (
	running scopeState = false
	parked  scopeState = true
)

// Writer is one write scope that is running and not parked.
type Writer struct {
	Label string
	Age   time.Duration // the Gate clock's now minus the scope's start
}

// BusyError means a Pause gave up: these writers were still running when its
// drain time ended.
type BusyError struct{ Writers []Writer }

func (e *BusyError) Error() string {
	if len(e.Writers) == 0 {
		return "writers busy: another snapshot or restore is running"
	}

	labels := make([]string, len(e.Writers))
	for i, w := range e.Writers {
		labels[i] = fmt.Sprintf("%s (%s)", w.Label, w.Age.Round(time.Millisecond))
	}

	return "writers busy: " + strings.Join(labels, ", ")
}

// IsBusy reports whether err holds a *BusyError.
func IsBusy(err error) bool {
	var busy *BusyError

	return errors.As(err, &busy)
}

// NewGate returns a Gate that takes the ages of its scopes and the drain time
// of a Pause from clock.
func NewGate(clock Clock) *Gate { return &Gate{clock: clock} }

type scopeKey struct{}

// scope is one write scope. It never changes: the Gate holds its state.
type scope struct {
	gate  *Gate
	label string
	start time.Time
}

// EnterContext starts a write scope carried in the returned context, and
// returns the function that ends it. A ctx that already carries a live scope
// of g gets no new one: the nested call is a no-op. A scope that has ended,
// for example one inherited through context.WithoutCancel by work that
// outlives its request, does not count: a new scope starts. A new scope waits
// while a Pause holds the writers, even when ctx ends first: work that goes on
// after its caller left must not write during the pause.
func (g *Gate) EnterContext(ctx context.Context, label string) (scoped context.Context, exit func()) {
	return g.enter(ctx, label, nil)
}

// EnterOwned is EnterContext for a goroutine whose owner cancels ctx and then
// waits for it, as a lifecycle.Pool does. An install closes the pools of the
// state it replaced during its pause, so when closed ends first the wait ends
// too and the work goes on without a scope: what it writes to is thrown away.
// closed is the Done channel of the owner's context; the end of ctx alone, for
// example one canceled job, does not end the wait.
func (g *Gate) EnterOwned(ctx context.Context, closed <-chan struct{}, label string) (scoped context.Context, exit func()) {
	scoped, end := g.enter(ctx, label, closed)
	if g == nil || g.ownedDone == nil {
		return scoped, end
	}

	return scoped, func() {
		end()
		g.ownedDone()
	}
}

// Detach starts a scope of its own for a goroutine that may outlive the scope
// in ctx, so its writes count after that scope ended or parked. The goroutine
// calls it first; the caller parks while it waits for the goroutine. Without a
// scope in ctx it is a no-op.
func Detach(ctx context.Context) (scoped context.Context, exit func()) {
	s, ok := ctx.Value(scopeKey{}).(*scope)
	if !ok {
		return ctx, func() {}
	}

	return s.gate.start(ctx, s.label, nil)
}

func (g *Gate) enter(ctx context.Context, label string, abandoned <-chan struct{}) (scoped context.Context, exit func()) {
	if g == nil {
		return ctx, func() {}
	}

	if s, ok := ctx.Value(scopeKey{}).(*scope); ok && s.gate == g && s.live() {
		return ctx, func() {}
	}

	return g.start(ctx, label, abandoned)
}

// start is enter for a context whose own scope, if any, does not count.
func (g *Gate) start(ctx context.Context, label string, abandoned <-chan struct{}) (scoped context.Context, exit func()) {
	s := &scope{gate: g, label: label, start: g.clock.Now()}

	for {
		g.scopes.Store(s, running)

		p := g.paused.Load()
		if p == nil {
			return context.WithValue(ctx, scopeKey{}, s), func() { g.end(s) }
		}

		g.end(s)

		select {
		case <-p.over:
		case <-abandoned:
			return ctx, func() {}
		}
	}
}

func (g *Gate) end(s *scope) {
	g.scopes.Delete(s)
	g.paused.Load().signal()
}

// Pause stops new scopes from starting and parked ones from resuming, and
// waits up to drain for the running ones to end or park. After it returns nil
// no writer runs until resume is called. When the drain time or ctx ends first
// the writers go on and the error is a *BusyError.
func (g *Gate) Pause(ctx context.Context, drain time.Duration) (resume func(), err error) {
	deadline := g.clock.After(drain)

	p := &pause{over: make(chan struct{}), retired: make(chan struct{}), changed: make(chan struct{}, 1)}

	if !g.begin(ctx, p, deadline) {
		return nil, &BusyError{Writers: g.Writers()}
	}

	resume = sync.OnceFunc(func() {
		g.paused.Store(nil)
		close(p.over)
	})

	for {
		busy := g.Writers()
		if len(busy) == 0 {
			return resume, nil
		}

		select {
		case <-p.changed:
			continue
		case <-deadline:
		case <-ctx.Done():
		}

		// Ages as they are now; none is left when the last one ended just late.
		if late := g.Writers(); len(late) > 0 {
			busy = late
		}

		resume()

		return nil, &BusyError{Writers: busy}
	}
}

// begin makes p the running pause once no other one runs, and reports false when
// deadline or ctx ends first.
func (g *Gate) begin(ctx context.Context, p *pause, deadline <-chan time.Time) bool {
	for !g.paused.CompareAndSwap(nil, p) {
		other := g.paused.Load()
		if other == nil {
			continue
		}

		select {
		case <-other.over:
		case <-deadline:
			return false
		case <-ctx.Done():
			return false
		}
	}

	return true
}

// Retire ends every scope, all of them parked. Call it once during a Pause,
// after new state replaced the one these scopes write to: their work goes on
// without waiting for the pause, and no later Pause waits for it.
func (g *Gate) Retire() {
	g.scopes.Range(func(s, _ any) bool {
		g.scopes.Delete(s)

		return true
	})

	if p := g.paused.Load(); p != nil {
		close(p.retired)
	}
}

// Writers returns the scopes that are running and not parked, oldest first.
// Scopes come and go while it reads, so the list is not one instant: it is for
// reports such as the shutdown warning, not for deciding anything.
func (g *Gate) Writers() []Writer {
	if g == nil {
		return nil
	}

	now := g.clock.Now()

	var out []Writer

	g.scopes.Range(func(k, state any) bool {
		if s, ok := k.(*scope); ok && state == running {
			out = append(out, Writer{Label: s.label, Age: now.Sub(s.start)})
		}

		return true
	})

	slices.SortFunc(out, func(a, b Writer) int { return cmp.Compare(b.Age, a.Age) })

	return out
}

// Park releases ctx's scope while the caller blocks on something that is not
// a state change (a long poll, a stream, a delay), and returns the function
// that takes it back. Park only where the state is consistent and never while
// holding a lock. Without a live scope, or while the scope is already parked,
// it returns a no-op, so nested parks are safe. A scope that is never resumed
// stays parked until it ends. Resuming waits while a Pause holds the writers.
func Park(ctx context.Context) (resume func()) {
	s, ok := ctx.Value(scopeKey{}).(*scope)
	if !ok || !s.gate.scopes.CompareAndSwap(s, running, parked) {
		return func() {}
	}

	s.gate.paused.Load().signal()

	return sync.OnceFunc(s.resume)
}

// resume takes a parked scope back. A scope that ended or was retired stays so.
func (s *scope) resume() {
	g := s.gate

	for g.scopes.CompareAndSwap(s, parked, running) {
		p := g.paused.Load()
		if p == nil {
			return
		}

		g.scopes.CompareAndSwap(s, running, parked)
		p.signal()

		select {
		case <-p.over:
		case <-p.retired:
		}
	}
}

// live reports whether the scope has not ended.
func (s *scope) live() bool {
	_, ok := s.gate.scopes.Load(s)

	return ok
}
