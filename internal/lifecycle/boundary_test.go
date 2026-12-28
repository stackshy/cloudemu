package lifecycle

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
)

// trace records the order in which effects ran.
type trace struct{ got []string }

func (tr *trace) effect(name string) func(context.Context) {
	return func(context.Context) { tr.got = append(tr.got, name) }
}

func (tr *trace) want(t *testing.T, when string, want ...string) {
	t.Helper()

	if !slices.Equal(tr.got, want) {
		t.Fatalf("%s: effects ran = %v, want %v", when, tr.got, want)
	}
}

func TestBoundaryNestedFlushesOnceAtTheOutermost(t *testing.T) {
	var tr trace

	outer, outerDone := Boundary(context.Background())
	Defer(outer, tr.effect("first"))

	inner, innerDone := Boundary(outer)
	Defer(inner, tr.effect("second"))
	innerDone()
	tr.want(t, "after the inner done")

	Defer(outer, tr.effect("third"))
	outerDone()
	tr.want(t, "after the outer done", "first", "second", "third")

	outerDone()
	tr.want(t, "after a second done", "first", "second", "third")
}

func TestBoundaryEffectMayDefer(t *testing.T) {
	var tr trace

	ctx, done := Boundary(context.Background())
	Defer(ctx, func(ctx context.Context) {
		nested, nestedDone := Boundary(ctx)
		Defer(nested, tr.effect("from the effect"))
		nestedDone()
		tr.effect("effect")(ctx)
	})
	Defer(ctx, tr.effect("next"))
	done()

	tr.want(t, "after done", "effect", "next", "from the effect")
}

// TestBoundaryEffectRunsAfterUnlock: a provider method defers its effect under
// its lock; the effect finds the lock free.
func TestBoundaryEffectRunsAfterUnlock(t *testing.T) {
	var (
		mu   sync.Mutex
		free bool
	)

	method := func(ctx context.Context) {
		mu.Lock()
		defer mu.Unlock()

		Defer(ctx, func(context.Context) {
			if free = mu.TryLock(); free {
				mu.Unlock()
			}
		})
	}

	ctx, done := Boundary(context.Background())
	method(ctx)
	done()

	if !free {
		t.Fatal("the effect did not run with the provider lock free")
	}
}

// TestBoundaryClosedAfterFlush: a ctx that outlives its call collects nothing,
// and a call made with it gets a boundary of its own.
func TestBoundaryClosedAfterFlush(t *testing.T) {
	var tr trace

	old, done := Boundary(context.Background())
	done()

	Defer(old, tr.effect("late"))
	tr.want(t, "Defer after the flush", "late")

	ctx, done := Boundary(old)
	Defer(ctx, tr.effect("new call"))
	tr.want(t, "before the new done", "late")
	done()
	tr.want(t, "after the new done", "late", "new call")
}

func TestBoundaryConcurrentDefers(t *testing.T) {
	const (
		workers = 8
		each    = 200
	)

	var (
		ran atomic.Int64
		wg  sync.WaitGroup
	)

	ctx, done := Boundary(context.Background())

	for range workers {
		wg.Add(1)

		go func() {
			defer wg.Done()

			for range each {
				Defer(ctx, func(context.Context) { ran.Add(1) })
			}
		}()
	}

	done() // races with the Defers: each effect runs in a flush or at once
	wg.Wait()
	done()

	if got := ran.Load(); got != workers*each {
		t.Fatalf("effects ran = %d, want %d", got, workers*each)
	}
}

func TestDeferWithoutBoundaryRunsAtOnce(t *testing.T) {
	var tr trace

	Defer(context.Background(), tr.effect("now"))
	tr.want(t, "after Defer", "now")
}

func TestDeferPassesItsContext(t *testing.T) {
	type key struct{}

	ctx, done := Boundary(context.Background())

	var got any

	Defer(context.WithValue(ctx, key{}, "caller"), func(ctx context.Context) { got = ctx.Value(key{}) })
	done()

	if got != "caller" {
		t.Fatalf("the effect's ctx value = %v, want the Defer call's", got)
	}
}

// TestBoundaryPerPoolJob: a job's effects run when the job returns, before the
// next job starts.
func TestBoundaryPerPoolJob(t *testing.T) {
	var tr trace

	p := NewPool(config.NewOptions(), "test", 1, 1)
	defer p.Close()

	ended := make(chan struct{})

	p.Submit(func(ctx context.Context) {
		p.Submit(func(context.Context) {
			tr.effect("second job")(ctx)
			close(ended)
		})
		Defer(ctx, tr.effect("effect"))
		tr.effect("first job")(ctx)
	})
	<-ended

	tr.want(t, "after both jobs", "first job", "effect", "second job")
}

func TestWithoutBoundaryMakesEachCallItsOwn(t *testing.T) {
	var tr trace

	outer, outerDone := Boundary(context.Background())
	Defer(outer, tr.effect("outer"))

	call, callDone := Boundary(WithoutBoundary(outer))
	Defer(call, tr.effect("inner"))
	tr.want(t, "inside the inner call")
	callDone()
	tr.want(t, "after the inner call", "inner")

	outerDone()
	tr.want(t, "after the outer call", "inner", "outer")
}
