package cloudrun

import (
	"context"
	"sync"
	"testing"
)

// TestConcurrentRuns runs one job from several goroutines while others read it.
// A stored value is never written in place, so the
// race detector must stay quiet and no write may be lost.
func TestConcurrentRuns(t *testing.T) {
	ctx := context.Background()
	m := newMockWithJob(t)

	jobs, err := m.ListJobs(ctx)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("jobs = %v, %v, want one", jobs, err)
	}

	job := jobs[0].Name

	const workers, iterations = 4, 25

	var wg sync.WaitGroup

	for range workers {
		wg.Add(2)

		go func() {
			defer wg.Done()

			for range iterations {
				exec, err := m.RunJob(ctx, job)
				if err != nil {
					t.Errorf("write: %v", err)
					return
				}

				if _, err := m.CancelExecution(ctx, exec.Name); err != nil {
					t.Errorf("write: %v", err)
					return
				}
			}
		}()

		go func() {
			defer wg.Done()

			for range iterations {
				_, _ = m.GetJob(ctx, job)
				_, _ = m.ListExecutions(ctx, job)
			}
		}()
	}

	wg.Wait()

	got, err := m.GetJob(ctx, job)
	if err != nil {
		t.Fatalf("get job: %v", err)
	}

	if got := int(got.ExecutionCount); got != workers*iterations {
		t.Fatalf("executions = %d, want %d", got, workers*iterations)
	}
}
