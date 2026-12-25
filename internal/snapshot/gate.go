package snapshot

import (
	"cmp"
	"context"
	"slices"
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

// gateShards spreads the live scopes over several locks, so concurrent
// requests rarely wait on each other to enter or leave.
const gateShards = 16

// Gate tracks the write scopes of a serve process. Every request, gRPC call,
// admin seed and background tick runs inside one, so a capture or an install
// can wait for one instant where no write is half done. Entering is an atomic
// add and one short lock. A nil Gate is a no-op: the library has no Gate.
type Gate struct {
	clock  Clock
	active atomic.Int64
	next   atomic.Uint64
	shards [gateShards]gateShard
}

// gateShard holds the live scopes of one stripe with their labels and start
// times, for the list of busy writers.
type gateShard struct {
	mu     sync.Mutex
	scopes map[*scope]struct{}
}

// Writer is one write scope that is running and not parked.
type Writer struct {
	Label string
	Age   time.Duration // the Gate clock's now minus the scope's start
}

// NewGate returns a Gate whose scope ages come from clock.
func NewGate(clock Clock) *Gate {
	g := &Gate{clock: clock}

	for i := range g.shards {
		g.shards[i].scopes = map[*scope]struct{}{}
	}

	return g
}

type scopeKey struct{}

// scope is one write scope. parked and exited change under mu; the Gate's
// counters change only through join and leave, which mu orders.
type scope struct {
	gate  *Gate
	label string
	start time.Time
	shard *gateShard

	mu     sync.Mutex
	parked bool
	exited bool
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

	s := &scope{gate: g, label: label, start: g.clock.Now(), shard: &g.shards[g.next.Add(1)%gateShards]}
	g.join(s)

	return context.WithValue(ctx, scopeKey{}, s), s.exit
}

// Writers returns the scopes that are running and not parked, oldest first.
// It reads one shard at a time, so the list is not one instant: it is for
// reports such as the shutdown warning, not for deciding anything.
func (g *Gate) Writers() []Writer {
	if g == nil || g.active.Load() == 0 {
		return nil
	}

	now := g.clock.Now()

	var out []Writer

	for i := range g.shards {
		sh := &g.shards[i]

		sh.mu.Lock()
		for s := range sh.scopes {
			out = append(out, Writer{Label: s.label, Age: now.Sub(s.start)})
		}
		sh.mu.Unlock()
	}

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
	if !ok || !s.park() {
		return func() {}
	}

	return sync.OnceFunc(s.resume)
}

func (g *Gate) join(s *scope) {
	g.active.Add(1)

	s.shard.mu.Lock()
	s.shard.scopes[s] = struct{}{}
	s.shard.mu.Unlock()
}

func (g *Gate) leave(s *scope) {
	s.shard.mu.Lock()
	delete(s.shard.scopes, s)
	s.shard.mu.Unlock()

	g.active.Add(-1)
}

func (s *scope) live() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return !s.exited
}

func (s *scope) exit() {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.exited {
		return
	}

	s.exited = true

	if !s.parked {
		s.gate.leave(s)
	}
}

func (s *scope) park() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.exited || s.parked {
		return false
	}

	s.parked = true
	s.gate.leave(s)

	return true
}

func (s *scope) resume() {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.exited || !s.parked {
		return
	}

	s.parked = false
	s.gate.join(s)
}
