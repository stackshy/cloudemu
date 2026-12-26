package intercept

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

// waitClock records each wait and how many write scopes ran during it. After
// fires at once, or never when block is set.
type waitClock struct {
	config.Clock

	gate    *snapshot.Gate
	waits   []time.Duration
	writers []int
	block   bool
}

func newWaitClock() *waitClock {
	fc := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))

	return &waitClock{Clock: fc, gate: snapshot.NewGate(fc)}
}

func (c *waitClock) After(d time.Duration) <-chan time.Time {
	c.waits = append(c.waits, d)
	c.writers = append(c.writers, len(c.gate.Writers()))

	if c.block {
		return nil
	}

	return c.Clock.After(d)
}

const testDelay = 50 * time.Millisecond

func TestDelayParksAndMarks(t *testing.T) {
	clock := newWaitClock()

	ctx, exit := clock.gate.EnterContext(t.Context(), "request")
	defer exit()

	assert.False(t, Delayed(ctx))

	marked, err := Delay(ctx, clock, testDelay)
	require.NoError(t, err)

	assert.True(t, Delayed(marked))
	assert.False(t, Delayed(ctx), "the caller's ctx stays unmarked")
	assert.Equal(t, []time.Duration{testDelay}, clock.waits)
	assert.Equal(t, []int{0}, clock.writers, "the write scope is parked for the wait")
	assert.Len(t, clock.gate.Writers(), 1, "and runs again after it")
}

func TestDelayStopsWithTheRequest(t *testing.T) {
	clock := newWaitClock()
	clock.block = true

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	marked, err := Delay(ctx, clock, testDelay)
	require.ErrorIs(t, err, context.Canceled)
	assert.True(t, Delayed(marked))
}

func latencyChain(clock config.Clock, in ...config.Interceptor) *Chain {
	return New(config.NewOptions(config.WithClock(clock), config.WithLatency(testDelay), config.WithInterceptors(in...)), "aws")
}

func TestLatencyStepWaitsOncePerCall(t *testing.T) {
	clock := newWaitClock()
	chain := latencyChain(clock)
	op := config.Op{Service: "storage", Operation: "PutObject", CanFail: true}

	call := func(ctx context.Context) {
		t.Helper()

		// The provider calls another driver method with the ctx it got.
		require.NoError(t, CallE(ctx, chain, op, nil, func(ctx context.Context) error {
			return CallE(ctx, chain, op, nil, func(context.Context) error { return nil })
		}))
	}

	call(t.Context())
	assert.Len(t, clock.waits, 1, "a call waits once, the calls inside it do not wait again")

	call(t.Context())
	assert.Len(t, clock.waits, 2, "the next call waits again")

	marked, err := Delay(t.Context(), config.NewFakeClock(time.Now()), testDelay)
	require.NoError(t, err)

	call(marked)
	assert.Len(t, clock.waits, 2, "a request that had its delay does not wait")
}

// TestLatencyStepOrder: observers are outside the wait, the limit and fault
// stages inside it.
func TestLatencyStepOrder(t *testing.T) {
	clock := newWaitClock()
	before := map[config.Stage]int{}

	var in []config.Interceptor

	for _, stage := range []config.Stage{config.StageFault, config.StageLimit, config.StageObserve} {
		in = append(in, stageProbe{stage: stage, see: func() { before[stage] = len(clock.waits) }})
	}

	require.NoError(t, CallE(t.Context(), latencyChain(clock, in...), config.Op{CanFail: true}, nil,
		func(context.Context) error { return nil }))
	assert.Equal(t, map[config.Stage]int{config.StageObserve: 0, config.StageLimit: 1, config.StageFault: 1}, before)
}

type stageProbe struct {
	stage config.Stage
	see   func()
}

func (p stageProbe) Stage() config.Stage { return p.stage }

func (p stageProbe) Intercept(ctx context.Context, _ *config.Call, next func(context.Context) error) error {
	p.see()

	return next(ctx)
}

// TestLatencyStepCanceled: a canceled call does not reach the provider. A
// method with no error result cannot say so and runs.
func TestLatencyStepCanceled(t *testing.T) {
	clock := newWaitClock()
	clock.block = true
	chain := latencyChain(clock)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	err := CallE(ctx, chain, config.Op{CanFail: true}, nil, func(context.Context) error {
		t.Error("the provider ran for a canceled call")

		return nil
	})
	require.ErrorIs(t, err, context.Canceled)

	assert.Equal(t, 7, Call1N(ctx, chain, config.Op{}, nil, func(context.Context) int { return 7 }))
}
