package lifecycle

import (
	"context"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

// DefaultQueue is the queue size of a delivery pool (owner decision 7: a full
// queue of 10,000 drops the job, and the caller counts it the way its cloud
// reports a failed delivery).
const DefaultQueue = 10000

// Pool runs jobs on a bounded number of workers fed by a bounded queue. A
// worker exists only while there is work for it. Submit never blocks.
type Pool struct {
	group *Group
	// gate is the serve process's writer gate. Each job runs in a write scope
	// of it, named name, so a snapshot never sees half of a job's changes. It
	// is nil in the library and for a ReadOnly pool.
	gate *snapshot.Gate
	name string

	workers, size int

	// queue holds the jobs no worker took yet and running counts the workers.
	// The group's lock guards both.
	queue   []job
	running int
}

type job func(ctx context.Context)

// PoolOption changes how a pool runs its jobs.
type PoolOption func(*Pool)

// ReadOnly runs the jobs outside the writer gate: they change no saved state,
// and may last for hours (a Live Tail session).
func ReadOnly() PoolOption {
	return func(p *Pool) { p.gate = nil }
}

// NewPool returns a pool of at most workers jobs at once and queue jobs
// waiting. name labels its write scopes. With a queue of 0 a job either runs
// at once or is refused.
//
// A job that waits for something outside the emulator (an HTTP call, a delay)
// parks its write scope with snapshot.Park, so a snapshot need not wait for it.
func NewPool(o *config.Options, name string, workers, queue int, opts ...PoolOption) *Pool {
	p := &Pool{group: NewGroup(), gate: o.StateGate, name: name, workers: max(workers, 1), size: max(queue, 0)}

	for _, opt := range opts {
		opt(p)
	}

	return p
}

// Submit runs fn on a worker, or queues it. It reports false, and drops fn,
// when the queue is full or the pool is closed; the caller counts the drop
// the way its cloud reports a failed delivery. fn gets the pool's context,
// which ends when the pool is closed or reset.
func (p *Pool) Submit(fn func(ctx context.Context)) bool {
	accepted := false

	p.group.ifOpen(func(cur *generation) {
		switch {
		case p.running < p.workers:
			p.running++
			accepted = true

			cur.start(func(ctx context.Context) { p.work(ctx, cur, fn) })
		case len(p.queue) < p.size:
			p.queue = append(p.queue, fn)
			accepted = true
		}
	})

	return accepted
}

// After calls fn once d of wall-clock time has passed, unless the pool is
// closed or reset first. It holds no worker while it waits. fn runs in a write
// scope like a job and must not block; it usually submits the next attempt of
// a delivery that failed.
func (p *Pool) After(d time.Duration, fn func()) {
	p.group.ifOpen(func(cur *generation) {
		time.AfterFunc(d, func() {
			p.group.ifOpen(func(now *generation) {
				if now == cur {
					cur.start(func(ctx context.Context) { p.run(ctx, func(context.Context) { fn() }) })
				}
			})
		})
	})
}

// Context is the pool's current context. Work the owner runs outside the pool
// but that must stop with it derives from it.
func (p *Pool) Context() context.Context {
	p.group.mu.Lock()
	defer p.group.mu.Unlock()

	return p.group.cur.ctx
}

// Reset cancels the running jobs, drops the queued ones and waits for the
// workers, and leaves the pool ready for new jobs: a Restore calls it, because
// the jobs belong to the state it replaces. Do not call it from a job or
// holding a lock a job takes.
func (p *Pool) Reset() {
	p.group.reset(func() { p.queue, p.running = nil, 0 })
}

// Close cancels the running jobs, drops the queued ones and waits for the
// workers. It is safe to call more than once.
func (p *Pool) Close() error {
	return p.group.Close()
}

// work runs next and then the queued jobs of its generation until none is left.
// next runs even when the pool was closed since Submit took it: its owner may
// wait for the job to end.
func (p *Pool) work(ctx context.Context, own *generation, next job) {
	for next != nil {
		p.run(ctx, next)

		next = p.take(own)
	}
}

// run runs one job inside its own write scope and boundary. Close waits for the
// job, also while an install that replaced the pool's state holds the writers.
func (p *Pool) run(ctx context.Context, fn job) {
	ctx, exit := p.gate.EnterOwned(ctx, p.name)
	defer exit()

	ctx, done := Boundary(ctx)
	defer done()

	fn(ctx)
}

// take returns the oldest queued job, or nil when the worker of generation own
// must stop: the queue is empty, or the pool was closed or reset.
func (p *Pool) take(own *generation) job {
	var next job

	p.group.ifOpen(func(cur *generation) {
		switch {
		case cur != own:
		case len(p.queue) == 0:
			p.running--
		default:
			next = p.queue[0]
			p.queue[0] = nil
			p.queue = p.queue[1:]
		}
	})

	return next
}
