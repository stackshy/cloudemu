package lifecycle

import (
	"context"
	"errors"
	"io"
	"slices"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
)

type countingCloser struct {
	n     int
	err   error
	order *[]*countingCloser
}

func (c *countingCloser) Close() error {
	c.n++

	if c.order != nil {
		*c.order = append(*c.order, c)
	}

	return c.err
}

type noCloser struct{}

func TestDiscoverFindsExportedClosersOnce(t *testing.T) {
	shared := &countingCloser{}
	failing := &countingCloser{err: errors.New("boom")}

	p := &struct {
		A       *countingCloser
		B       *countingCloser // the same value as A, as AWS regions share globals
		C       io.Closer       // an interface field holding a closer
		Nil     *countingCloser
		NilIfc  io.Closer
		Plain   *noCloser
		private *countingCloser
	}{A: shared, B: shared, C: failing, Plain: &noCloser{}, private: &countingCloser{}}

	got := Discover(p)
	if want := []io.Closer{shared, shared, failing}; !slices.Equal(got.Closers, want) || got.Tickables != nil {
		t.Fatalf("Discover = %+v, want the closers of A, B and C", got)
	}

	if err := CloseAll(got.Closers); err == nil || err.Error() != "boom" {
		t.Fatalf("CloseAll = %v, want the failing closer's error", err)
	}

	if shared.n != 1 || failing.n != 1 || p.private.n != 0 {
		t.Fatalf("closed shared %d, failing %d, private %d times; want 1, 1, 0", shared.n, failing.n, p.private.n)
	}

	var unset *countingCloser

	for _, p := range []any{nil, 3, unset} {
		if got := Discover(p); got.Closers != nil || got.Tickables != nil {
			t.Fatalf("Discover(%v) = %+v, want nothing", p, got)
		}
	}
}

// TestCloseOnceAcrossRegions: three regions share their global service, each
// has a worker of its own, and a region keeps an engine it was given in an
// unexported field. Each global and each worker closes once, last found first,
// and no engine closes.
func TestCloseOnceAcrossRegions(t *testing.T) {
	type region struct {
		Global, Worker *countingCloser
		engine         *countingCloser
	}

	var order []*countingCloser

	global, engine := &countingCloser{order: &order}, &countingCloser{order: &order}

	var (
		lists   [][]io.Closer
		workers []*countingCloser
	)

	for range 3 {
		r := &region{Global: global, Worker: &countingCloser{order: &order}, engine: engine}
		workers = append(workers, r.Worker)
		lists = append(lists, Discover(r).Closers)
	}

	if err := CloseAll(lists...); err != nil {
		t.Fatal(err)
	}

	if want := []*countingCloser{workers[2], workers[1], workers[0], global}; !slices.Equal(order, want) {
		t.Fatalf("closed %d values, want each worker and the global once in reverse order", len(order))
	}
}

// phased is a Tickable of a set phase; plain is one with none.
type (
	phased struct{ phase int }
	plain  struct{ name string }
)

func (*phased) Tick(context.Context, time.Time) bool { return false }
func (p *phased) TickPhase() int                     { return p.phase }
func (*plain) Tick(context.Context, time.Time) bool  { return false }

type tickFunc func()

func (tickFunc) Tick(context.Context, time.Time) bool { return false }

func TestTicksOrdersByPhaseAndDropsRepeats(t *testing.T) {
	settle, monitor := &phased{config.TickPhaseSettle}, &phased{config.TickPhaseMonitor}
	a, b := &plain{"a"}, &plain{"b"}

	parts := Discover(&struct {
		Settle, Monitor *phased
		A, B            *plain
	}{settle, monitor, a, b})

	got := Ticks(parts.Tickables, []config.Tickable{b, a})
	if want := []config.Tickable{a, b, monitor, settle}; !slices.Equal(got, want) {
		t.Fatalf("Ticks = %v, want %v", got, want)
	}

	// A func cannot be compared, so it is never taken for a repeat.
	fn := tickFunc(func() {})
	if got := Ticks([]config.Tickable{fn, fn}); len(got) != 2 {
		t.Fatalf("Ticks of two funcs = %d, want 2", len(got))
	}
}
