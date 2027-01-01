package eventbridge

import (
	"context"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

// TestConcurrentBusRaceFree publishes events and toggles a rule on the default
// bus while other goroutines list its rules. A stored bus and rule are never
// written in place, so the race detector must stay quiet.
func TestConcurrentBusRaceFree(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	if _, err := m.PutRule(ctx, &driver.RuleConfig{Name: "r", EventPattern: `{"source":["my.app"]}`}); err != nil {
		t.Fatalf("put rule: %v", err)
	}

	const workers, iterations = 8, 25

	var wg sync.WaitGroup

	for w := 0; w < workers; w++ {
		wg.Add(2)

		go func(w int) {
			defer wg.Done()

			for i := 0; i < iterations; i++ {
				if _, err := m.PutEvents(ctx, []driver.Event{{Source: "my.app", DetailType: "T", Detail: "{}"}}); err != nil {
					t.Errorf("put events: %v", err)
					return
				}

				if (w+i)%2 == 0 {
					_ = m.DisableRule(ctx, "", "r")
				} else {
					_ = m.EnableRule(ctx, "", "r")
				}
			}
		}(w)

		go func() {
			defer wg.Done()

			for i := 0; i < iterations; i++ {
				_, _ = m.ListRules(ctx, "")
			}
		}()
	}

	wg.Wait()

	rules, err := m.ListRules(ctx, "")
	if err != nil {
		t.Fatalf("list rules: %v", err)
	}

	if len(rules) != 1 {
		t.Fatalf("rules = %d, want 1", len(rules))
	}
}

// TestRemoveTargetsCannotSplitTargetLimitCheck parks RemoveTargets([t1]) at its
// delete, then parks PutTargets([t1, t6]) behind it, on a rule that holds t1 to
// t5. The delete must finish before the limit check starts. If it lands inside
// the check, t1 counts as present and as gone, and the rule ends with six targets.
func TestRemoveTargetsCannotSplitTargetLimitCheck(t *testing.T) {
	const arn = "arn:aws:sqs:us-east-1:123456789012:q"

	ctx := context.Background()
	m, _ := newTestMock()

	_, err := m.PutRule(ctx, &driver.RuleConfig{Name: "r", ScheduleExpression: "rate(5 minutes)"})
	require.NoError(t, err)

	full := make([]driver.Target, 0, maxTargetsPerRule)
	for _, id := range []string{"t1", "t2", "t3", "t4", "t5"} {
		full = append(full, driver.Target{ID: id, ARN: arn})
	}

	require.NoError(t, m.PutTargets(ctx, "", "r", full))

	// Repeats of t6 count once. They keep the check running after it has seen
	// t1, so a delete that does not wait for the check lands inside it.
	const repeats = 100_000

	put := []driver.Target{{ID: "t1", ARN: arn}}
	for range repeats {
		put = append(put, driver.Target{ID: "t6", ARN: arn})
	}

	bd, ok := m.buses.Get(defaultBusName)
	require.True(t, ok)
	rd, ok := bd.rules.Get("r")
	require.True(t, ok)

	var wg sync.WaitGroup

	held, release := make(chan struct{}), make(chan struct{})
	unlock := sync.OnceFunc(func() { close(release) })

	defer wg.Wait()
	defer unlock()

	// Hold the lock of the target store, so both calls stop at it.
	wg.Add(1)

	go func() {
		defer wg.Done()

		_, _ = rd.targets.Mutate("t1", func(*driver.Target) error {
			close(held)
			<-release

			return nil
		})
	}()

	<-held

	var removeErr, putErr error

	wg.Add(1)

	go func() {
		defer wg.Done()

		removeErr = m.RemoveTargets(ctx, "", "r", []string{"t1"})
	}()

	waitForLockWait(t, "(*Mock).RemoveTargets(")

	wg.Add(1)

	go func() {
		defer wg.Done()

		putErr = m.PutTargets(ctx, "", "r", put)
	}()

	waitForLockWait(t, "(*Mock).PutTargets(")
	unlock()
	wg.Wait()

	require.NoError(t, removeErr)

	targets, err := m.ListTargets(ctx, "", "r")
	require.NoError(t, err)
	assert.LessOrEqual(t, len(targets), maxTargetsPerRule)
	assert.Equal(t, errors.ResourceExhausted, errors.GetCode(putErr), "put error = %v", putErr)

	rule, err := m.GetRule(ctx, "", "r")
	require.NoError(t, err)
	assert.ElementsMatch(t, targets, rule.Targets)
}

// waitForLockWait waits until a goroutine running the function fn is blocked on
// a sync lock.
func waitForLockWait(t *testing.T, fn string) {
	t.Helper()

	buf := make([]byte, 1<<20)

	require.Eventually(t, func() bool {
		stacks := string(buf[:runtime.Stack(buf, true)])
		for _, g := range strings.Split(stacks, "\n\n") {
			state, frames, _ := strings.Cut(g, "\n")
			if strings.Contains(state, "[sync.") && strings.Contains(frames, fn) {
				return true
			}
		}

		return false
	}, 10*time.Second, time.Millisecond, "%s never waited for a lock", fn)
}
