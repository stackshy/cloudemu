package metrics

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCollectorBounded: a million calls of a few operations keep a fixed number
// of series, and none of the calls is lost.
func TestCollectorBounded(t *testing.T) {
	const (
		calls = 1_000_000
		ops   = 4
	)

	c := NewCollector(config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)))
	failed := errors.New("failed")

	for i := range calls {
		call := &config.Call{Cloud: "aws", Op: config.Op{Service: "storage", Native: "s3", Operation: strconv.Itoa(i % ops)}}

		_ = c.Intercept(t.Context(), call, func(context.Context) error {
			if i%ops == 0 {
				return failed
			}

			return nil
		})
	}

	// calls_total and call_duration per operation, errors_total for one.
	require.Len(t, c.All(), 2*ops+1)
	assert.Equal(t, calls, NewQuery(c).ByName("calls_total").Count())
	assert.InDelta(t, calls, NewQuery(c).ByName("calls_total").Sum(), 0)
	assert.Equal(t, calls/ops, NewQuery(c).ByName("errors_total").Count())
}

// TestCollectorIntercept: each call is counted and timed on the collector's
// clock under its labels.
func TestCollectorIntercept(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	c := NewCollector(clock)
	call := &config.Call{Cloud: "gcp", Op: config.Op{Service: "storage", Native: "gcs", Operation: "GetObject"}}

	for _, d := range []time.Duration{time.Millisecond, 200 * time.Millisecond, time.Minute} {
		require.NoError(t, c.Intercept(t.Context(), call, func(context.Context) error {
			clock.Advance(d)

			return nil
		}))
	}

	got := NewQuery(c).ByName("call_duration").ByLabel("cloud", "gcp").ByLabel("native", "gcs").Results()
	require.Len(t, got, 1)

	m := got[0]
	assert.Equal(t, map[string]string{"cloud": "gcp", "service": "storage", "native": "gcs", "operation": "GetObject"}, m.Labels)
	assert.InDelta(t, 60.201, m.Value, 1e-9)
	assert.Equal(t, 3, m.Count)
	assert.Equal(t, clock.Now(), m.Timestamp)

	inBuckets := map[float64]int{}

	for _, b := range m.Buckets {
		if b.Count > 0 {
			inBuckets[b.UpperBound] = b.Count
		}
	}

	assert.Equal(t, map[float64]int{0.001: 1, 0.5: 1}, inBuckets, "the minute is past the last bucket")
}

func TestNewCollector_NeedsClock(t *testing.T) {
	assert.Panics(t, func() { NewCollector(nil) })
}
