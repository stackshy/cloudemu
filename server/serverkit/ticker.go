package serverkit

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

// tickSource returns the Tickables to call on one tick. It runs on every tick,
// so a reset that swaps providers or a newly built AWS region is picked up.
type tickSource func() []config.Tickable

// tickEntry is one registered source and the interval it runs on.
type tickEntry struct {
	interval time.Duration
	source   tickSource
}

// scheduler runs the serve background ticks. Each entry gets its own
// goroutine and ticker. It is only started by Serve, so library mode never
// ticks. Every Tick runs in its own write scope of gate, on a ctx that ends
// when the scheduler stops.
type scheduler struct {
	clock    config.Clock
	gate     *snapshot.Gate
	onChange func() // called when any Tickable reports a change

	entries []tickEntry

	cancel context.CancelFunc // ends the loops and their Ticks; nil when not running
	wg     sync.WaitGroup
}

func newScheduler(clock config.Clock, gate *snapshot.Gate, onChange func()) *scheduler {
	return &scheduler{clock: clock, gate: gate, onChange: onChange}
}

// add registers a source. An interval of zero or less turns the entry off.
// Call it before start.
func (s *scheduler) add(interval time.Duration, source tickSource) {
	if interval <= 0 {
		return
	}

	s.entries = append(s.entries, tickEntry{interval: interval, source: source})
}

// start launches one goroutine per entry. It is a no-op when already running.
func (s *scheduler) start() {
	if s.cancel != nil {
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel

	for _, e := range s.entries {
		s.wg.Add(1)

		go s.loop(ctx, e)
	}
}

func (s *scheduler) loop(ctx context.Context, e tickEntry) {
	defer s.wg.Done()

	t := time.NewTicker(e.interval)
	defer t.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if s.runOnce(ctx, e.source) && s.onChange != nil {
				s.onChange()
			}
		}
	}
}

// runOnce ticks every Tickable the source returns and reports whether any of
// them changed state.
func (s *scheduler) runOnce(ctx context.Context, source tickSource) bool {
	now := s.clock.Now()
	changed := false

	for _, t := range source() {
		if t != nil && s.tickOne(ctx, t, now) {
			changed = true
		}
	}

	return changed
}

// tickOne runs one Tick inside its own write scope.
func (s *scheduler) tickOne(ctx context.Context, t config.Tickable, now time.Time) bool {
	ctx, exit := s.gate.EnterContext(ctx, fmt.Sprintf("tick %T", t))
	defer exit()

	return safeTick(ctx, t, now)
}

// safeTick runs one Tick and then the effects it deferred, and recovers a
// panic of either, so a bug in one service's background work cannot take the
// whole server down. A Tick that panicked drops its effects.
func safeTick(ctx context.Context, t config.Tickable, now time.Time) (changed bool) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("background tick panicked: %v", r)

			changed = false
		}
	}()

	ctx, done := lifecycle.Boundary(ctx)
	changed = t.Tick(ctx, now)

	done()

	return changed
}

// stop halts every entry and waits for its goroutine to exit. It is safe to
// call more than once and when start never ran.
func (s *scheduler) stop() {
	if s.cancel == nil {
		return
	}

	s.cancel()
	s.wg.Wait()
	s.cancel = nil
}

// tickFunc adapts a plain function to config.Tickable.
type tickFunc func(ctx context.Context, now time.Time) bool

func (f tickFunc) Tick(ctx context.Context, now time.Time) bool { return f(ctx, now) }
