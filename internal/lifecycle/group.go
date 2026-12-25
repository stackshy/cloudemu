// Package lifecycle runs the background work of a provider service. Every
// goroutine runs under the context of the Group or Pool that started it, and
// Close cancels that context and waits for the goroutines, so no work of a
// state survives a reset, a restore or a shutdown.
package lifecycle

import (
	"context"
	"sync"
)

// Group owns a set of goroutines that share one context.
type Group struct {
	ctx    context.Context //nolint:containedctx // the group's lifetime; Close cancels it
	cancel context.CancelFunc

	mu     sync.Mutex
	closed bool
	wg     sync.WaitGroup
}

// NewGroup returns an open group.
func NewGroup() *Group {
	ctx, cancel := context.WithCancel(context.Background())

	return &Group{ctx: ctx, cancel: cancel}
}

// Start runs fn on a new goroutine with the group's context. It reports false,
// and does not run fn, once the group is closed.
func (g *Group) Start(fn func(ctx context.Context)) bool {
	return g.ifOpen(func() bool {
		g.goLocked(fn)

		return true
	})
}

// Close cancels the group's context and waits for its goroutines. It is safe
// to call more than once.
func (g *Group) Close() error {
	g.mu.Lock()
	g.closed = true
	g.mu.Unlock()

	g.cancel()
	g.wg.Wait()

	return nil
}

// ifOpen runs fn under the group's lock unless the group is closed, so no
// goroutine starts after Close.
func (g *Group) ifOpen(fn func() bool) bool {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.closed {
		return false
	}

	return fn()
}

// goLocked starts fn. The caller holds g.mu and checked the group is open.
func (g *Group) goLocked(fn func(ctx context.Context)) {
	g.wg.Add(1)

	go func() {
		defer g.wg.Done()

		fn(g.ctx)
	}()
}
