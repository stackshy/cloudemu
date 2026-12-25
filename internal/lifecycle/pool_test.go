package lifecycle

import (
	"context"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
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
	p := NewPool(2, 3)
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
	p := NewPool(4, 100)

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
	p := NewPool(4, 1000)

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
