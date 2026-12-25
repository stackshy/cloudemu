package snapshot

import (
	"cmp"
	"context"
	"slices"
	"sync"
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

// NewGate returns a Gate whose scope ages come from clock.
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
// outlives its request, does not count: a new scope starts.
func (g *Gate) EnterContext(ctx context.Context, label string) (scoped context.Context, exit func()) {
	if g == nil {
		return ctx, func() {}
	}

	if s, ok := ctx.Value(scopeKey{}).(*scope); ok && s.gate == g && s.live() {
		return ctx, func() {}
	}

	s := &scope{gate: g, label: label, start: g.clock.Now()}
	g.scopes.Store(s, running)

	return context.WithValue(ctx, scopeKey{}, s), func() { g.scopes.Delete(s) }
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
// stays parked until it ends.
func Park(ctx context.Context) (resume func()) {
	s, ok := ctx.Value(scopeKey{}).(*scope)
	if !ok || !s.gate.scopes.CompareAndSwap(s, running, parked) {
		return func() {}
	}

	return sync.OnceFunc(func() { s.gate.scopes.CompareAndSwap(s, parked, running) })
}

// live reports whether the scope has not ended.
func (s *scope) live() bool {
	_, ok := s.gate.scopes.Load(s)

	return ok
}
