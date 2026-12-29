// Package lifecycle runs the background work of a provider service. Every
// goroutine runs under the context of the Group or Pool that started it, and
// Close cancels that context and waits for the goroutines, so no work of a
// state survives a reset, a restore or a shutdown. Provider and server code
// starts its goroutines here (TestGuardGoroutines).
package lifecycle

import (
	"context"
	"sync"
)

// Group owns a set of goroutines that share one context.
type Group struct {
	mu sync.Mutex
	// cur is what Start joins. Reset replaces it; once Close canceled it, the
	// group is closed.
	cur *generation
}

// generation is the goroutines one Close or Reset stops together.
type generation struct {
	ctx    context.Context //nolint:containedctx // the generation's lifetime; Close and Reset cancel it
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

func newGeneration() *generation {
	ctx, cancel := context.WithCancel(context.Background())

	return &generation{ctx: ctx, cancel: cancel}
}

// start runs fn on a new goroutine. The caller holds the group's lock and
// knows the generation is the open one, so no goroutine starts after stop.
func (g *generation) start(fn func(ctx context.Context)) {
	g.wg.Add(1)

	go func() {
		defer g.wg.Done()

		fn(g.ctx)
	}()
}

// stop cancels the generation and waits for its goroutines.
func (g *generation) stop() {
	g.cancel()
	g.wg.Wait()
}

// NewGroup returns an open group.
func NewGroup() *Group {
	return &Group{cur: newGeneration()}
}

// Start runs fn on a new goroutine with the group's context. It reports false,
// and does not run fn, once the group is closed.
func (g *Group) Start(fn func(ctx context.Context)) bool {
	return g.ifOpen(func(cur *generation) { cur.start(fn) })
}

// Close cancels the group's context and waits for its goroutines. It is safe
// to call more than once. Do not call it holding a lock the goroutines take.
func (g *Group) Close() error {
	g.mu.Lock()
	cur := g.cur
	cur.cancel()
	g.mu.Unlock()

	cur.stop()

	return nil
}

// reset stops the running goroutines like Close, but leaves the group open
// with a new context. swap runs in the same locked step that replaces it. A
// closed group stays closed.
func (g *Group) reset(swap func()) {
	var old, next *generation

	if !g.ifOpen(func(cur *generation) {
		old, next = cur, newGeneration()
		g.cur = next

		// A Close during this reset waits for the old goroutines too.
		next.wg.Add(1)

		swap()
	}) {
		return
	}

	defer next.wg.Done()

	old.stop()
}

// ifOpen calls fn with the current generation under the group's lock. It
// reports false, and does not call fn, once the group is closed.
func (g *Group) ifOpen(fn func(cur *generation)) bool {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.cur.ctx.Err() != nil {
		return false
	}

	fn(g.cur)

	return true
}
