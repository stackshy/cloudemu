package cloudwatchlogs

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/services/logging/driver"
)

func TestMetricFilterCount(t *testing.T) {
	m := newTestMock()

	_, err := m.CreateLogGroup(t.Context(), driver.LogGroupConfig{Name: "grp"})
	require.NoError(t, err)

	count := func() int {
		groups, err := m.ListAWSLogGroups(t.Context(), driver.ListLogGroupsFilter{})
		require.NoError(t, err)
		require.Len(t, groups, 1)

		return groups[0].MetricFilterCount
	}

	assert.Zero(t, count())
	require.NoError(t, m.PutMetricFilter(t.Context(), &driver.MetricFilterConfig{
		Name: "f", LogGroup: "grp", FilterPattern: "ERROR", MetricName: "Errors", MetricNamespace: "App", MetricValue: "1",
	}))
	assert.Equal(t, 1, count())
	require.NoError(t, m.DeleteMetricFilter(t.Context(), "grp", "f"))
	assert.Zero(t, count())
}
