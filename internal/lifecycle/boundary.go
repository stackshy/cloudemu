package lifecycle

import (
	"context"
	"sync"
)

type boundaryKey struct{}

// effects is the list one boundary collects. It is closed once a flush found
// it empty, so a ctx that outlives its call does not collect effects nobody
// would run.
type effects struct {
	mu     sync.Mutex
	list   []effect
	closed bool
}

type effect struct {
	ctx context.Context //nolint:containedctx // the ctx of the Defer call, handed to run
	run func(ctx context.Context)
}

// Boundary returns ctx carrying an effect list, and the function that runs
// the list in order. The caller calls done when it holds no lock. A Boundary
// inside an open one is a no-op, so only the outermost flushes. An effect may
// call Defer again: that effect runs at the end of the same flush.
func Boundary(ctx context.Context) (scoped context.Context, done func()) {
	if e, ok := ctx.Value(boundaryKey{}).(*effects); ok && e.open() {
		return ctx, func() {}
	}

	e := &effects{}

	return context.WithValue(ctx, boundaryKey{}, e), e.flush
}

// Defer hands fn, a side effect on another service, to the boundary of ctx.
// It runs after the call that set the boundary returned, when no provider lock
// is held. Without a boundary fn runs at once: raw Mock calls from outside the
// factory skip the interceptors and the boundary.
func Defer(ctx context.Context, fn func(ctx context.Context)) {
	if e, ok := ctx.Value(boundaryKey{}).(*effects); ok && e.add(effect{ctx: ctx, run: fn}) {
		return
	}

	fn(ctx)
}

func (e *effects) open() bool {
	e.mu.Lock()
	defer e.mu.Unlock()

	return !e.closed
}

// add appends an effect. It reports false when the list is closed.
func (e *effects) add(f effect) bool {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.closed {
		return false
	}

	e.list = append(e.list, f)

	return true
}

// flush runs the effects oldest first until none is left, and closes the list.
func (e *effects) flush() {
	for {
		f, ok := e.next()
		if !ok {
			return
		}

		f.run(f.ctx)
	}
}

func (e *effects) next() (effect, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if len(e.list) == 0 {
		e.closed = true

		return effect{}, false
	}

	f := e.list[0]
	e.list[0] = effect{}
	e.list = e.list[1:]

	return f, true
}
