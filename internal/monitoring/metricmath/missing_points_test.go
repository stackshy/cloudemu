package metricmath_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/internal/monitoring/metricmath"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

func evalPair(t *testing.T, expr string, a, b metricmath.Series) metricmath.Series {
	t.Helper()

	f := &fixedFetcher{series: map[string]metricmath.Series{"A": a, "B": b}}
	queries := []driver.MetricDataQuery{
		{ID: "a", MetricStat: stat("A", 60), ReturnData: boolPtr(false)},
		{ID: "b", MetricStat: stat("B", 60), ReturnData: boolPtr(false)},
		{ID: "e", Expression: expr},
	}

	s, err := metricmath.New(queries, f.fetch).Resolve("e")
	require.NoError(t, err)

	return s
}

// "Missing values in a time series are treated as 0." A timestamp that either
// series has gets a point.
func TestMissingPointsAreZero(t *testing.T) {
	a := metricmath.Series{Timestamps: at(0, 1), Values: []float64{4, 6}}
	b := metricmath.Series{Timestamps: at(1, 2), Values: []float64{2, 8}}

	s := evalPair(t, "a+b", a, b)
	assert.Equal(t, at(0, 1, 2), s.Timestamps)
	assert.Equal(t, []float64{4, 8, 8}, s.Values)

	s = evalPair(t, "a-b", a, b)
	assert.Equal(t, []float64{4, 4, -8}, s.Values)

	// Minute 0 has no b, so the divisor is 0 and the point is dropped.
	s = evalPair(t, "a/b", a, b)
	assert.Equal(t, at(1, 2), s.Timestamps)
	assert.Equal(t, []float64{3, 0}, s.Values)
}

// "If the value of a data point causes a function to attempt to divide by
// zero, the data point is dropped."
func TestDivisionByZeroDropsThePoint(t *testing.T) {
	a := metricmath.Series{Timestamps: at(0, 1), Values: []float64{10, 20}}
	z := metricmath.Series{Timestamps: at(0, 1), Values: []float64{0, 5}}

	s := evalPair(t, "a/b", a, z)
	assert.Equal(t, at(1), s.Timestamps)
	assert.Equal(t, []float64{4}, s.Values)

	// A scalar divisor of 0 drops every point, and 1/0 has no value at all.
	assert.Empty(t, evalPair(t, "a/0", a, z).Values)
	assert.Empty(t, evalPair(t, "1/0", a, z).Values)
}
