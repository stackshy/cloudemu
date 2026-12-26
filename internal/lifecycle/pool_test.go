package lifecycle

import (
	"context"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

const testWait = 5 * time.Second

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()

	for deadline := time.Now().Add(testWait); !cond(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func TestGroupCloseCancelsAndWaits(t *testing.T) {
	g := NewGroup()

	var stopped atomic.Int32

	for range 8 {
		if !g.Start(func(ctx context.Context) {
			<-ctx.Done()
			stopped.Add(1)
		}) {
			t.Fatal("Start on an open group reported false")
		}
	}

	if err := g.Close(); err != nil {
		t.Fatal(err)
	}

	if got := stopped.Load(); got != 8 {
		t.Fatalf("Close returned with %d of 8 goroutines stopped", got)
	}

	if g.Start(func(context.Context) { t.Error("a closed group ran a goroutine") }) {
		t.Fatal("Start on a closed group reported true")
	}

	if err := g.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

func TestPoolBoundsWorkersAndDropsWhenFull(t *testing.T) {
	p := NewPool(config.NewOptions(), "test", 2, 3)
	release := make(chan struct{})

	var running, ran atomic.Int32

	job := func(ctx context.Context) {
		running.Add(1)

		select {
		case <-release:
		case <-ctx.Done():
		}

		ran.Add(1)
	}

	for range 2 {
		if !p.Submit(job) {
			t.Fatal("Submit with free workers reported false")
		}
	}

	waitFor(t, "two running jobs", func() bool { return running.Load() == 2 })

	for range 3 {
		if !p.Submit(job) {
			t.Fatal("Submit with queue room reported false")
		}
	}

	if p.Submit(job) {
		t.Fatal("Submit to a full queue reported true")
	}

	if got := running.Load(); got != 2 {
		t.Fatalf("%d jobs run at once, want 2", got)
	}

	close(release)
	waitFor(t, "every queued job", func() bool { return ran.Load() == 5 })

	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestPoolCloseDropsQueuedAndCancelsRunning(t *testing.T) {
	before := runtime.NumGoroutine()
	p := NewPool(config.NewOptions(), "test", 4, 100)

	var started, canceled, late atomic.Int32

	for range 4 {
		p.Submit(func(ctx context.Context) {
			started.Add(1)
			<-ctx.Done()
			canceled.Add(1)
		})
	}

	waitFor(t, "four running jobs", func() bool { return started.Load() == 4 })

	for range 50 {
		p.Submit(func(context.Context) { late.Add(1) })
	}

	if err := p.Close(); err != nil {
		t.Fatal(err)
	}

	if got := canceled.Load(); got != 4 {
		t.Fatalf("Close returned with %d of 4 running jobs canceled", got)
	}

	if got := late.Load(); got != 0 {
		t.Fatalf("%d queued jobs ran after Close", got)
	}

	if p.Submit(func(context.Context) {}) {
		t.Fatal("Submit to a closed pool reported true")
	}

	waitFor(t, "the workers to exit", func() bool { return runtime.NumGoroutine() <= before })
}

// TestPoolConcurrentSubmitAndClose runs Submit from 8 goroutines while the
// pool closes; under -race it shows Submit and Close share no unguarded state,
// and no job starts after Close returned.
func TestPoolConcurrentSubmitAndClose(t *testing.T) {
	p := NewPool(config.NewOptions(), "test", 4, 1000)

	var closedAt atomic.Int64

	var wg sync.WaitGroup

	for range 8 {
		wg.Go(func() {
			for range 200 {
				p.Submit(func(context.Context) {
					if closedAt.Load() != 0 {
						t.Error("a job started after Close returned")
					}
				})
			}
		})
	}

	time.Sleep(time.Millisecond)

	if err := p.Close(); err != nil {
		t.Fatal(err)
	}

	closedAt.Store(time.Now().UnixNano())
	wg.Wait()
}

// TestPoolConcurrentUse runs Submit, After, Reset and Close from 8 goroutines
// each. Under -race it shows they share no unguarded state; whatever their
// order, no job runs once Close has returned.
func TestPoolConcurrentUse(t *testing.T) {
	p := NewPool(config.NewOptions(), "test", 4, 100)

	var (
		wg     sync.WaitGroup
		closed atomic.Bool
	)

	job := func(context.Context) {
		if closed.Load() {
			t.Error("a job ran after Close returned")
		}
	}

	for i := range 8 {
		wg.Go(func() {
			for range 200 {
				p.Submit(job)
				p.After(time.Microsecond, func() { p.Submit(job) })
			}

			if i%2 == 0 {
				p.Reset()
			}
		})
	}

	time.Sleep(time.Millisecond)

	for range 8 {
		wg.Go(func() { _ = p.Close() })
	}

	if err := p.Close(); err != nil {
		t.Fatal(err)
	}

	closed.Store(true)
	wg.Wait()
	p.Reset()

	if p.Submit(job) {
		t.Fatal("Reset opened a closed pool again")
	}
}

func TestPoolResetCancelsJobsAndTakesNewOnes(t *testing.T) {
	p := NewPool(config.NewOptions(), "test", 1, 10)
	defer p.Close()

	started := make(chan struct{})

	var canceled, late atomic.Bool

	p.Submit(func(ctx context.Context) {
		close(started)
		<-ctx.Done()
		canceled.Store(true)
	})
	p.Submit(func(context.Context) { late.Store(true) })
	<-started
	p.After(10*time.Millisecond, func() { late.Store(true) })

	old := p.Context()

	p.Reset()

	if !canceled.Load() || old.Err() == nil {
		t.Fatal("Reset returned before the running job was canceled and done")
	}

	done := make(chan struct{})
	if !p.Submit(func(context.Context) { close(done) }) {
		t.Fatal("a reset pool takes no job")
	}

	<-done
	time.Sleep(50 * time.Millisecond)

	if late.Load() {
		t.Fatal("a queued or delayed job ran after Reset")
	}

	if p.Context().Err() != nil {
		t.Fatal("a reset pool has a canceled context")
	}
}

func TestPoolAfterRunsOnce(t *testing.T) {
	p := NewPool(config.NewOptions(), "test", 1, 1)

	var ran atomic.Int32

	p.After(time.Millisecond, func() { ran.Add(1) })
	waitFor(t, "the delayed call", func() bool { return ran.Load() == 1 })

	p.After(20*time.Millisecond, func() { ran.Add(1) })

	if err := p.Close(); err != nil {
		t.Fatal(err)
	}

	time.Sleep(50 * time.Millisecond)

	if got := ran.Load(); got != 1 {
		t.Fatalf("a delayed call ran after Close (%d runs)", got)
	}
}

// TestPoolWithoutQueueRefusesWhenBusy: with a queue of 0 the number of workers
// is an exact quota.
func TestPoolWithoutQueueRefusesWhenBusy(t *testing.T) {
	p := NewPool(config.NewOptions(), "test", 3, 0)
	defer p.Close()

	release := make(chan struct{})

	for i := range 3 {
		if !p.Submit(func(context.Context) { <-release }) {
			t.Fatalf("job %d refused with a free worker", i)
		}
	}

	if p.Submit(func(context.Context) {}) {
		t.Fatal("a fourth job was accepted")
	}

	close(release)
	waitFor(t, "a worker to end", func() bool { return p.Submit(func(context.Context) {}) })
}

// TestPoolJobsRunInWriteScopes: a job is a writer of the serve gate until it
// ends, one that parks is not, and a ReadOnly pool's job never is.
func TestPoolJobsRunInWriteScopes(t *testing.T) {
	gate := snapshot.NewGate(config.RealClock{})
	o := config.NewOptions(config.WithStateGate(gate))

	writers := func(job func(ctx context.Context, look func()), opts ...PoolOption) []snapshot.Writer {
		var seen []snapshot.Writer

		p := NewPool(o, "deliveries", 1, 0, opts...)
		done := make(chan struct{})

		p.Submit(func(ctx context.Context) {
			defer close(done)

			job(ctx, func() { seen = gate.Writers() })
		})
		<-done

		if err := p.Close(); err != nil {
			t.Fatal(err)
		}

		return seen
	}

	if got := writers(func(_ context.Context, look func()) { look() }); len(got) != 1 || got[0].Label != "deliveries" {
		t.Errorf("a running job's scopes = %+v, want one named deliveries", got)
	}

	if got := writers(func(ctx context.Context, look func()) {
		defer snapshot.Park(ctx)()

		look()
	}); len(got) != 0 {
		t.Errorf("a parked job's scopes = %+v, want none", got)
	}

	if got := writers(func(_ context.Context, look func()) { look() }, ReadOnly()); len(got) != 0 {
		t.Errorf("a ReadOnly job's scopes = %+v, want none", got)
	}

	if got := gate.Writers(); len(got) != 0 {
		t.Errorf("scopes left after the jobs: %+v", got)
	}
}

// TestPoolCloseWaitsForReset closes a pool while a Reset still waits for a
// job: Close returns only after that job.
func TestPoolCloseWaitsForReset(t *testing.T) {
	p := NewPool(config.NewOptions(), "test", 1, 0)
	release := make(chan struct{})

	var done atomic.Bool

	p.Submit(func(context.Context) {
		<-release
		done.Store(true)
	})

	old := p.Context()

	var wg sync.WaitGroup

	wg.Go(p.Reset)
	<-old.Done()

	time.AfterFunc(20*time.Millisecond, func() { close(release) })

	if err := p.Close(); err != nil {
		t.Fatal(err)
	}

	if !done.Load() {
		t.Error("Close returned while a job from before the reset ran")
	}

	wg.Wait()
}
