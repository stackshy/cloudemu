package metricmath_test

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/internal/monitoring/metricmath"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// One result per query in query order: nothing for ReturnData=false, one
// series for a metric, one per item of an array, and the two edges of a band.
func TestEvaluate(t *testing.T) {
	f := &fixedFetcher{series: map[string]metricmath.Series{
		"A": minutesSeries(8, 12, 8, 12, 10),
		"B": minutesSeries(1, 2, 3, 4, 5),
	}}

	out, err := metricmath.Evaluate(&metricmath.Input{
		Queries: []driver.MetricDataQuery{
			{ID: "m1", MetricStat: stat("A", 60)},
			{ID: "m2", MetricStat: stat("B", 60), ReturnData: boolPtr(false)},
			{ID: "e1", Expression: "m1 + m2"},
			{ID: "all", Expression: "METRICS()"},
			{ID: "ad1", Expression: "ANOMALY_DETECTION_BAND(m1, 2)"},
		},
		Fetch: f.fetch, Start: base, End: base.Add(5 * time.Minute),
	})
	require.NoError(t, err)
	require.Len(t, out, 5)

	require.Len(t, out[0], 1)
	assert.Equal(t, []float64{8, 12, 8, 12, 10}, out[0][0].Values)
	assert.Nil(t, out[1])
	require.Len(t, out[2], 1)
	assert.Equal(t, []float64{9, 14, 11, 16, 15}, out[2][0].Values)
	assert.Len(t, out[3], 2)
	require.Len(t, out[4], 2)
	assert.Equal(t, at(3, 4), out[4][0].Timestamps)
	assert.Less(t, out[4][0].Values[0], out[4][1].Values[0], "the lower edge comes first")
}

func TestEvaluateReturnsFetchError(t *testing.T) {
	boom := errors.New("boom")

	_, err := metricmath.Evaluate(&metricmath.Input{
		Queries: []driver.MetricDataQuery{{ID: "m1", MetricStat: stat("A", 60)}},
		Fetch:   func(*driver.MetricStat, int) (metricmath.Series, error) { return metricmath.Series{}, boom },
	})
	assert.ErrorIs(t, err, boom)
}
