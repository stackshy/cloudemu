package lifecycle

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
)

type boundaryKey struct{}

// effects is the list one boundary collects. It is closed once a flush found
// it empty, so a ctx that outlives its call does not collect effects nobody
// would run.
type effects struct {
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
	if e, ok := ctx.Value(boundaryKey{}).(*memstore.Cell[effects]); ok && !e.Load().closed {
		return ctx, func() {}
	}

	e := memstore.NewCell(effects{})

	return context.WithValue(ctx, boundaryKey{}, e), func() { flush(e) }
}

// WithoutBoundary returns ctx outside the boundary it is in, for the code of a
// user that runs inside a call: a function handler or a workflow. Each service
// call that code makes is a call of its own, whose effects run when it returns
// and not when the function or workflow ends. The caller holds no lock.
func WithoutBoundary(ctx context.Context) context.Context {
	return context.WithValue(ctx, boundaryKey{}, nil)
}

// Defer hands fn, a side effect on another service, to the boundary of ctx.
// It runs after the call that set the boundary returned, when no provider lock
// is held. Without a boundary fn runs at once: raw Mock calls from outside the
// factory skip the interceptors and the boundary.
func Defer(ctx context.Context, fn func(ctx context.Context)) {
	if e, ok := ctx.Value(boundaryKey{}).(*memstore.Cell[effects]); ok && add(e, effect{ctx: ctx, run: fn}) {
		return
	}

	fn(ctx)
}

// add appends f to the open list in e. It reports false when the list is
// closed.
func add(e *memstore.Cell[effects], f effect) (added bool) {
	_ = e.Mutate(func(l *effects) error {
		if added = !l.closed; added {
			l.list = append(l.list, f)
		}

		return nil
	})

	return added
}

// flush runs the effects oldest first until none is left, and closes the list.
func flush(e *memstore.Cell[effects]) {
	for {
		batch := take(e)
		if len(batch) == 0 {
			return
		}

		for _, f := range batch {
			f.run(f.ctx)
		}
	}
}

// take empties the list, or closes it when it is empty already.
func take(e *memstore.Cell[effects]) (batch []effect) {
	_ = e.Mutate(func(l *effects) error {
		batch, l.list = l.list, nil
		l.closed = len(batch) == 0

		return nil
	})

	return batch
}
