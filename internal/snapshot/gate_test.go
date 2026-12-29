package snapshot

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// stepClock is a clock the test moves by hand.
type stepClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *stepClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.now
}

func (c *stepClock) After(time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	ch <- c.Now()

	return ch
}

func (c *stepClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.now = c.now.Add(d)
}

func newTestGate() (*Gate, *stepClock) {
	c := &stepClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}

	return NewGate(c), c
}

func labels(g *Gate) []string {
	var out []string
	for _, w := range g.Writers() {
		out = append(out, w.Label)
	}

	return out
}

func wantWriters(t *testing.T, g *Gate, want ...string) {
	t.Helper()

	got := labels(g)
	if len(got) != len(want) {
		t.Fatalf("writers = %v, want %v", got, want)
	}

	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("writers = %v, want %v", got, want)
		}
	}
}

// wantNoScopes fails when the Gate still holds a scope, parked ones included.
func wantNoScopes(t *testing.T, g *Gate) {
	t.Helper()

	g.scopes.Range(func(k, state any) bool {
		t.Errorf("scope %+v (parked: %v) is left in the Gate", k, state)

		return true
	})
}

func TestGateNilIsNoOp(t *testing.T) {
	var g *Gate

	ctx, exit := g.EnterContext(t.Context(), "nil")
	if ctx != t.Context() {
		t.Fatal("a nil Gate returned a new context")
	}

	Park(ctx)()
	exit()

	if g.Writers() != nil {
		t.Fatal("a nil Gate has writers")
	}
}

func TestGateNestedEnterIsNoOp(t *testing.T) {
	g, _ := newTestGate()

	ctx, exit := g.EnterContext(t.Context(), "outer")
	inner, innerExit := g.EnterContext(ctx, "inner")

	if inner != ctx {
		t.Fatal("a nested EnterContext returned a new context")
	}

	wantWriters(t, g, "outer")
	innerExit()
	wantWriters(t, g, "outer")
	exit()
	wantWriters(t, g)
}

// Work that outlives its request inherits the request's ctx through
// context.WithoutCancel. Once the request's scope has ended, entering again
// starts a scope of its own.
func TestGateExitedScopeStartsNewScope(t *testing.T) {
	g, _ := newTestGate()

	ctx, exit := g.EnterContext(t.Context(), "request")
	later := context.WithoutCancel(ctx)

	exit()
	wantWriters(t, g)

	_, laterExit := g.EnterContext(later, "async")
	wantWriters(t, g, "async")
	laterExit()
	wantWriters(t, g)
}

func TestGateScopeOfOtherGateStartsNewScope(t *testing.T) {
	a, _ := newTestGate()
	b, _ := newTestGate()

	ctx, exitA := a.EnterContext(t.Context(), "a")
	_, exitB := b.EnterContext(ctx, "b")

	wantWriters(t, a, "a")
	wantWriters(t, b, "b")
	exitB()
	exitA()
	wantWriters(t, a)
	wantWriters(t, b)
}

func TestParkIsIdempotent(t *testing.T) {
	g, _ := newTestGate()

	ctx, exit := g.EnterContext(t.Context(), "poll")
	defer exit()

	resume := Park(ctx)
	wantWriters(t, g)

	nested := Park(ctx) // already parked: a no-op
	nested()
	wantWriters(t, g)

	resume()
	wantWriters(t, g, "poll")

	resume() // a second resume does not enter twice
	wantWriters(t, g, "poll")
}

func TestParkWithoutScopeIsNoOp(t *testing.T) {
	g, _ := newTestGate()

	Park(t.Context())()
	wantWriters(t, g)
}

// A scope that ends while parked leaves the Gate once, and a resume after
// the end does not bring it back.
func TestGateExitWhileParked(t *testing.T) {
	g, _ := newTestGate()

	ctx, exit := g.EnterContext(t.Context(), "stream")
	resume := Park(ctx)

	exit()
	resume()
	exit()
	wantWriters(t, g)

	wantNoScopes(t, g)
}

func TestGateWritersAgeOnGateClock(t *testing.T) {
	g, clock := newTestGate()

	_, exitOld := g.EnterContext(t.Context(), "old")
	defer exitOld()

	clock.advance(3 * time.Second)

	_, exitNew := g.EnterContext(t.Context(), "new")
	defer exitNew()

	clock.advance(time.Second)

	ws := g.Writers()
	if len(ws) != 2 || ws[0].Label != "old" || ws[0].Age != 4*time.Second || ws[1].Age != time.Second {
		t.Fatalf("writers = %+v, want old (4s) then new (1s)", ws)
	}
}

// 64 writers enter, park, resume and leave at once. A writer always sees its
// own running scope, never sees it while parked, and the Gate ends empty.
// Writers is not one instant, so its length is not checked for a bound.
func TestGate64Writers(t *testing.T) {
	const writers, rounds = 64, 200

	g, _ := newTestGate()

	var wg sync.WaitGroup

	for i := range writers {
		wg.Go(func() {
			label := "writer " + strconv.Itoa(i)

			for range rounds {
				ctx, exit := g.EnterContext(t.Context(), label)
				if !slices.Contains(labels(g), label) {
					t.Errorf("%s is running and not listed", label)
				}

				resume := Park(ctx)
				if slices.Contains(labels(g), label) {
					t.Errorf("%s is parked and still listed", label)
				}

				resume()

				if !slices.Contains(labels(g), label) {
					t.Errorf("%s resumed and is not listed", label)
				}

				exit()
			}
		})
	}

	wg.Wait()
	wantWriters(t, g)

	wantNoScopes(t, g)
}

// One scope parked, resumed and ended from many goroutines at once ends for
// good: a resume that loses to the exit does not bring it back.
func TestGateScopeRace(t *testing.T) {
	g, _ := newTestGate()

	for range 500 {
		ctx, exit := g.EnterContext(t.Context(), "request")

		var wg sync.WaitGroup

		for range 4 {
			wg.Go(func() { Park(ctx)() })
		}

		wg.Go(exit)
		wg.Wait()
	}

	wantNoScopes(t, g)
}

// BenchmarkGateScope is the cost of one write scope that parks once, with
// requests on every CPU.
func BenchmarkGateScope(b *testing.B) {
	g := NewGate(&stepClock{})

	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			ctx, exit := g.EnterContext(context.Background(), "request")
			Park(ctx)()
			exit()
		}
	})
}

// timerClock is a clock whose After is real time, for the tests where a Pause
// waits for a writer.
type timerClock struct{}

func (timerClock) Now() time.Time                         { return time.Now() }
func (timerClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

const drainTime = 10 * time.Second

// wantBlocked fails when ch closes within a short wait.
func wantBlocked(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()

	select {
	case <-ch:
		t.Fatalf("%s did not wait for the pause", what)
	case <-time.After(30 * time.Millisecond):
	}
}

func wantDone(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()

	select {
	case <-ch:
	case <-time.After(drainTime):
		t.Fatalf("%s still waits", what)
	}
}

// async runs fn on a goroutine and returns a channel closed when it is done.
func async(fn func()) <-chan struct{} {
	done := make(chan struct{})

	go func() {
		defer close(done)

		fn()
	}()

	return done
}

func mustPause(t *testing.T, g *Gate) (resume func()) {
	t.Helper()

	resume, err := g.Pause(t.Context(), drainTime)
	if err != nil {
		t.Fatalf("Pause: %v", err)
	}

	return resume
}

func TestPauseWaitsForActiveWriter(t *testing.T) {
	g := NewGate(timerClock{})
	_, exit := g.EnterContext(t.Context(), "writer")

	var resume func()

	paused := async(func() { resume = mustPause(t, g) })
	wantBlocked(t, paused, "Pause with a running writer")
	exit()
	wantDone(t, paused, "Pause")

	entered := async(func() {
		_, exit := g.EnterContext(t.Context(), "next")
		exit()
	})
	wantBlocked(t, entered, "a new writer")
	resume()
	wantDone(t, entered, "the new writer")
	wantNoScopes(t, g)
}

func TestPauseIgnoresParkedWriter(t *testing.T) {
	g := NewGate(timerClock{})
	ctx, exit := g.EnterContext(t.Context(), "long poll")
	unpark := Park(ctx)

	resume := mustPause(t, g)

	back := async(unpark)
	wantBlocked(t, back, "a parked writer")
	resume()
	wantDone(t, back, "the parked writer")
	wantWriters(t, g, "long poll")
	exit()
	wantNoScopes(t, g)
}

// A writer that parks while Pause waits lets it go on.
func TestPauseSeesWriterPark(t *testing.T) {
	g := NewGate(timerClock{})
	ctx, exit := g.EnterContext(t.Context(), "writer")

	defer exit()

	paused := async(func() { mustPause(t, g)() })
	wantBlocked(t, paused, "Pause with a running writer")

	_ = Park(ctx)

	wantDone(t, paused, "Pause")
}

func TestPauseBusyErrorLabels(t *testing.T) {
	g, clock := newTestGate()
	_, exitA := g.EnterContext(t.Context(), "first")

	clock.advance(time.Second)

	_, exitB := g.EnterContext(t.Context(), "second")
	parked, exitC := g.EnterContext(t.Context(), "parked")
	_ = Park(parked)

	clock.advance(time.Second)

	_, err := g.Pause(t.Context(), 0)

	var busy *BusyError
	if !errors.As(err, &busy) {
		t.Fatalf("Pause = %v, want a BusyError", err)
	}

	if got, want := busy.Error(), "writers busy: first (2s), second (1s)"; got != want {
		t.Fatalf("BusyError = %q, want %q", got, want)
	}

	// The refused pause holds nobody.
	_, exitD := g.EnterContext(t.Context(), "after")

	for _, exit := range []func(){exitA, exitB, exitC, exitD} {
		exit()
	}

	mustPause(t, g)()
}

func TestPauseOneAtATime(t *testing.T) {
	g := NewGate(timerClock{})
	resume := mustPause(t, g)

	if _, err := g.Pause(t.Context(), time.Millisecond); err == nil || !strings.Contains(err.Error(), "another snapshot or restore") {
		t.Fatalf("second Pause = %v, want a BusyError naming the other one", err)
	}

	second := async(func() { mustPause(t, g)() })
	wantBlocked(t, second, "a second pause")
	resume()
	wantDone(t, second, "the second pause")
}

// Retire lets the work of the replaced state end during the pause, and later
// pauses do not wait for it.
func TestRetireReleasesParkedWriters(t *testing.T) {
	g := NewGate(timerClock{})
	ctx, exit := g.EnterContext(t.Context(), "old request")
	unpark := Park(ctx)
	resume := mustPause(t, g)

	back := async(unpark)
	wantBlocked(t, back, "a parked writer")
	g.Retire()
	wantDone(t, back, "a retired writer")

	entered := async(func() {
		_, exit := g.EnterContext(t.Context(), "new request")
		exit()
	})
	wantBlocked(t, entered, "a new writer after Retire")
	resume()
	wantDone(t, entered, "the new writer")

	mustPause(t, g)() // the old request still runs and holds nothing
	exit()
	wantNoScopes(t, g)
}

// The owner of a pool cancels its goroutines and waits for them during an
// install; a request whose client left still waits.
func TestEnterOwnedStopsWaitingWhenCanceled(t *testing.T) {
	g := NewGate(timerClock{})
	resume := mustPause(t, g)
	ctx, cancel := context.WithCancel(t.Context())

	owned := async(func() {
		_, exit := g.EnterOwned(ctx, ctx.Done(), "pool job")
		exit()
	})
	request := async(func() {
		_, exit := g.EnterContext(ctx, "request")
		exit()
	})

	wantBlocked(t, owned, "a pool job")
	cancel()
	wantDone(t, owned, "a pool job of a closed pool")
	wantBlocked(t, request, "a request whose client left")
	resume()
	wantDone(t, request, "the request")
}

// Pauses race writers that park, resume and end: no writer runs in a pause.
func TestPauseExcludesWritersRace(t *testing.T) {
	g := NewGate(timerClock{})

	var (
		wg   sync.WaitGroup
		held int // written by scopes, read in pauses: -race finds an overlap
		mu   sync.Mutex
	)

	write := func() {
		mu.Lock()
		defer mu.Unlock()

		held++
	}

	stop := make(chan struct{})

	for range 8 {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}

				ctx, exit := g.EnterContext(context.Background(), "writer")
				write()

				unpark := Park(ctx)
				unpark()
				write()
				exit()
			}
		})
	}

	for range 200 {
		resume := mustPause(t, g)
		before := held

		time.Sleep(10 * time.Microsecond)

		if held != before {
			t.Error("a writer ran during a pause")
		}

		resume()
	}

	close(stop)
	wg.Wait()
	wantNoScopes(t, g)
}
