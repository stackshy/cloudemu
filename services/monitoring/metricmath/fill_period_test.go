package metricmath_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	"github.com/stackshy/cloudemu/v2/services/monitoring/metricmath"
)

// finishes fails the test when f does not return in a few seconds, so an
// endless loop fails instead of hanging the run.
func finishes(t *testing.T, f func()) {
	t.Helper()

	done := make(chan struct{})

	go func() {
		defer close(done)
		f()
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("evaluation did not finish")
	}
}

// An entry Period too long for a time.Duration used to wrap the FILL grid
// step to a negative value (an endless loop) or to zero (a divide by zero).
func TestFillHugeEntryPeriodEnds(t *testing.T) {
	for _, p := range []int{1 << 40, 1 << 55, 9223372037} {
		l := lab{"v": ser(0, 1, 5, 2)}
		qs := l.queries("FILL(v, 0)")
		qs[len(qs)-1].Period = p

		finishes(t, func() {
			s, err := metricmath.New(qs, l.fetch).WithWindow(base, base.Add(20*time.Minute)).Resolve("e")
			require.NoError(t, err, p)
			assert.NotEmpty(t, s.Values, p)
		})
	}
}

// FILL over SEARCH fills on the period SEARCH reads at, not every minute.
func TestFillOverSearchUsesSearchPeriod(t *testing.T) {
	ids := []driver.MetricIdentifier{{Namespace: "N", MetricName: "M", Dimensions: map[string]string{"H": "a"}}}

	for _, tc := range []struct {
		expr string
		want []float64
	}{
		{`FILL(SEARCH('{N,H}', 'Sum', 300), 0)`, []float64{0, 0, 5, 4, 10, 0, 15, 0}},
		{`FILL(SEARCH('{N,H}', 'Sum', 60), 0)`, nil},
	} {
		qs := []driver.MetricDataQuery{{ID: "e", Expression: tc.expr}}

		items, err := metricmath.New(qs, func(*driver.MetricStat, int) (metricmath.Series, error) {
			return ser(5, 4), nil
		}).WithSearch(func() ([]driver.MetricIdentifier, error) { return ids, nil }).
			WithWindow(base, base.Add(20*time.Minute)).ResolveAll("e")
		require.NoError(t, err, tc.expr)
		require.Len(t, items, 1, tc.expr)

		if tc.want == nil {
			assert.Len(t, items[0].Series.Values, 20, tc.expr)
			continue
		}

		assert.Equal(t, tc.want, points(items[0].Series), tc.expr)
	}
}

func TestSearchPeriods(t *testing.T) {
	assert.Equal(t, []float64{61, 300},
		metricmath.SearchPeriods(`FILL(SEARCH('{N,H}', 'Sum', 61), 0) + SUM(SEARCH('{N,H}', 'Sum', 300))`))
	assert.Empty(t, metricmath.SearchPeriods(`SEARCH('{N,H}', 'Sum')`))
	assert.Empty(t, metricmath.SearchPeriods(`SEARCH('{N,H}', 'Sum', PERIOD(m1))`))
	assert.Empty(t, metricmath.SearchPeriods(`(m1 +`))
}
