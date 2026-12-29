package sfn_test

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/sfn/driver"
)

// TestConcurrentExecutionRaceFree starts executions of one state machine and
// tags and updates it while other goroutines describe and list them. Stored
// records are never written in place, so the race detector must stay quiet and
// no execution may be lost.
func TestConcurrentExecutionRaceFree(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)
	smArn := createSM(t, m, "hot")

	const workers, iterations = 8, 20

	var wg sync.WaitGroup

	for w := 0; w < workers; w++ {
		wg.Add(2)

		go func(w int) {
			defer wg.Done()

			for i := 0; i < iterations; i++ {
				exec, err := m.StartExecution(ctx, driver.StartExecutionInput{StateMachineArn: smArn, Name: fmt.Sprintf("w%d-%d", w, i)})
				if err != nil {
					t.Errorf("start: %v", err)
					return
				}

				_, _ = m.StopExecution(ctx, exec.ARN, "E", "c")
				_ = m.TagResource(ctx, smArn, map[string]string{fmt.Sprintf("k%d", w): "v"})
				_, _ = m.UpdateStateMachine(ctx, driver.UpdateStateMachineInput{ARN: smArn, Definition: definition})
			}
		}(w)

		go func() {
			defer wg.Done()

			for i := 0; i < iterations; i++ {
				_, _ = m.ListExecutions(ctx, smArn, "")
				_, _ = m.DescribeStateMachine(ctx, smArn)
			}
		}()
	}

	wg.Wait()

	execs, err := m.ListExecutions(ctx, smArn, "")
	if err != nil {
		t.Fatalf("list: %v", err)
	}

	if len(execs) != workers*iterations {
		t.Fatalf("executions = %d, want %d", len(execs), workers*iterations)
	}
}
