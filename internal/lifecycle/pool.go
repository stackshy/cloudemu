package lifecycle

import "context"

// DefaultQueue is the queue size of a delivery pool (owner decision 7: a full
// queue of 10,000 drops the job, and the caller counts it the way its cloud
// reports a failed delivery).
const DefaultQueue = 10000

// Pool runs jobs on a fixed number of workers fed by a bounded queue. Workers
// start with the first job. Submit never blocks.
type Pool struct {
	group   *Group
	workers int
	queue   chan func(ctx context.Context)
	started bool // under group.mu
}

// NewPool returns a pool of workers goroutines and a queue of queue jobs.
func NewPool(workers, queue int) *Pool {
	return &Pool{group: NewGroup(), workers: max(workers, 1), queue: make(chan func(context.Context), max(queue, 1))}
}

// Submit queues job. It reports false, and drops the job, when the queue is
// full or the pool is closed. A job gets the pool's context, which ends when
// the pool closes.
func (p *Pool) Submit(job func(ctx context.Context)) bool {
	return p.group.ifOpen(func() bool {
		if !p.started {
			p.started = true

			for range p.workers {
				p.group.goLocked(p.work)
			}
		}

		select {
		case p.queue <- job:
			return true
		default:
			return false
		}
	})
}

// Context is the pool's context, which ends when the pool closes. Work the
// owner runs outside the pool but that must stop with it derives from it.
func (p *Pool) Context() context.Context {
	return p.group.ctx
}

// Close cancels the running jobs, drops the queued ones and waits for the
// workers. It is safe to call more than once.
func (p *Pool) Close() error {
	return p.group.Close()
}

func (p *Pool) work(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case job := <-p.queue:
			if ctx.Err() != nil {
				return
			}

			job(ctx)
		}
	}
}
