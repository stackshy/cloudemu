package cloudtasks_test

import (
	"context"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/cloudtasks/driver"
)

// TestConcurrentQueueStateAndRuns runs one task and pauses, resumes and purges
// its queue from several goroutines while others read both and scribble on what
// they got. A stored value is never written in place and a caller only gets
// copies, so the race detector must stay quiet and no run may be lost.
func TestConcurrentQueueStateAndRuns(t *testing.T) {
	const workers, writes = 3, 40

	m, ctx := newMock(), context.Background()
	queue, other := parent+"/queues/race", parent+"/queues/purged"
	task := queue + "/tasks/one"

	for _, name := range []string{queue, other} {
		if _, err := m.CreateQueue(ctx, driver.QueueConfig{Name: name}); err != nil {
			t.Fatalf("CreateQueue: %v", err)
		}
	}

	if _, err := m.CreateTask(ctx, queue, httpCfg(task)); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	// scribble writes to a returned queue.
	scribble := func(op string, q *driver.Queue, err error) {
		if err != nil {
			t.Errorf("%s: %v", op, err)
			return
		}

		q.State = "scribble"
		q.RateLimits.MaxBurstSize = -1
	}

	var wg sync.WaitGroup

	for range workers {
		wg.Go(func() {
			for range writes {
				got, err := m.RunTask(ctx, task)
				if err != nil {
					t.Errorf("RunTask: %v", err)
					return
				}

				got.DispatchCount, got.HTTPRequest[0] = -1, 'x'
			}
		})
		wg.Go(func() {
			for range writes {
				q, err := m.PauseQueue(ctx, queue)
				scribble("PauseQueue", q, err)
				q, err = m.PurgeQueue(ctx, other)
				scribble("PurgeQueue", q, err)
				q, err = m.ResumeQueue(ctx, queue)
				scribble("ResumeQueue", q, err)
			}
		})
		wg.Go(func() {
			for range writes {
				q, err := m.GetQueue(ctx, queue)
				scribble("GetQueue", q, err)

				got, err := m.GetTask(ctx, task)
				if err != nil {
					t.Errorf("GetTask: %v", err)
					return
				}

				got.HTTPRequest[0] = 'x'
			}
		})
	}

	wg.Wait()

	got, err := m.GetTask(ctx, task)
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}

	if got.DispatchCount != workers*writes || got.HTTPRequest[0] != '{' {
		t.Fatalf("dispatchCount = %d, want %d; httpRequest = %s", got.DispatchCount, workers*writes, got.HTTPRequest)
	}

	q, err := m.GetQueue(ctx, queue)
	if err != nil || q.State != driver.StateRunning || q.RateLimits.MaxBurstSize < 0 {
		t.Fatalf("queue = %+v, %v; want RUNNING with its own rate limits", q, err)
	}
}
