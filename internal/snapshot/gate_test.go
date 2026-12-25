package snapshot

import (
	"context"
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

	if n := g.active.Load(); n != 0 {
		t.Fatalf("active = %d after the scope ended, want 0", n)
	}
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

// 64 writers enter, park, resume and leave at once. The Gate ends empty and
// never counts more writers than there are. Writers walks the shards one at
// a time, so its list is not one instant and is not checked for a bound.
func TestGate64Writers(t *testing.T) {
	const writers, rounds = 64, 200

	g, _ := newTestGate()

	var wg sync.WaitGroup

	for range writers {
		wg.Go(func() {
			for range rounds {
				ctx, exit := g.EnterContext(t.Context(), "writer")
				if n := g.active.Load(); n < 1 || n > writers {
					t.Errorf("%d writers counted, want 1 to %d", n, writers)
				}

				for _, w := range g.Writers() {
					if w.Label != "writer" {
						t.Errorf("listed writer %q", w.Label)
					}
				}

				resume := Park(ctx)
				resume()
				exit()
			}
		})
	}

	wg.Wait()
	wantWriters(t, g)

	if n := g.active.Load(); n != 0 {
		t.Fatalf("active = %d after every writer left, want 0", n)
	}
}
