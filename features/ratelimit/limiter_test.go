package ratelimit

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/intercept"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNew_NeedsClock(t *testing.T) {
	assert.NotNil(t, New(10, 5, config.NewFakeClock(time.Now())))
	assert.Panics(t, func() { New(1, 1, nil) })
}

// TestIntercept_OncePerRequest: a request takes one token however many driver
// calls it makes, a refused request stays refused, and a call without a request
// mark is a request of its own.
func TestIntercept_OncePerRequest(t *testing.T) {
	l := New(1, 2, config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)))
	reached := 0
	call := func(ctx context.Context, canFail bool) error {
		c := &config.Call{Op: config.Op{Service: "storage", Operation: "PutObject", CanFail: canFail}}

		return l.Intercept(ctx, c, func(context.Context) error {
			reached++

			return nil
		})
	}

	for range 2 {
		request := intercept.WithRequest(t.Context())

		for range 3 {
			require.NoError(t, call(request, true))
		}
	}

	refused := intercept.WithRequest(t.Context())

	for range 2 {
		assert.True(t, cerrors.IsThrottled(call(refused, true)))
	}

	assert.True(t, cerrors.IsThrottled(call(t.Context(), true)))
	assert.Equal(t, 6, reached)

	require.NoError(t, call(refused, false), "a call that cannot fail is let through")
	assert.Equal(t, 7, reached)
}

func TestAllow_UnderLimit(t *testing.T) {
	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	l := New(10, 5, fc)

	for i := 0; i < 5; i++ {
		err := l.Allow()
		require.NoError(t, err, "call %d should be allowed", i)
	}
}

func TestAllow_OverLimit(t *testing.T) {
	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	l := New(10, 3, fc)

	for i := 0; i < 3; i++ {
		err := l.Allow()
		require.NoError(t, err)
	}

	err := l.Allow()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "rate limit exceeded")
}

func TestAllow_RefillAfterTime(t *testing.T) {
	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	l := New(1, 1, fc) // 1 token/sec, burst of 1

	err := l.Allow()
	require.NoError(t, err)

	err = l.Allow()
	require.Error(t, err)

	fc.Advance(2 * time.Second)

	err = l.Allow()
	require.NoError(t, err)
}

func TestAllow_BurstCap(t *testing.T) {
	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	l := New(100, 2, fc) // high rate, but burst of 2

	fc.Advance(10 * time.Second) // would accumulate 1000 tokens, but capped at 2

	err := l.Allow()
	require.NoError(t, err)

	err = l.Allow()
	require.NoError(t, err)

	err = l.Allow()
	require.Error(t, err)
}
