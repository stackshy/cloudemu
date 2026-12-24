package elasticache

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/aws/cloudwatch"
	"github.com/stackshy/cloudemu/v2/services/cache/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newMonitoredMock() (*Mock, *cloudwatch.Mock, *config.FakeClock) {
	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(config.WithClock(fc), config.WithRegion("us-east-1"))
	cw := cloudwatch.New(opts)
	m := New(opts)
	m.SetMonitoring(cw)

	return m, cw, fc
}

func readNodeMetric(t *testing.T, cw *cloudwatch.Mock, fc *config.FakeClock, name, cluster string) *mondriver.MetricDataResult {
	t.Helper()

	res, err := cw.GetMetricData(context.Background(), mondriver.GetMetricInput{
		Namespace: "AWS/ElastiCache", MetricName: name,
		Dimensions: map[string]string{"CacheClusterId": cluster, "CacheNodeId": "0001"},
		StartTime:  fc.Now().Add(-time.Hour), EndTime: fc.Now().Add(time.Minute), Period: 60, Stat: "Average",
	})
	require.NoError(t, err)

	return res
}

func TestClusterEmitsRealMetricSet(t *testing.T) {
	m, cw, fc := newMonitoredMock()

	_, err := m.CreateCache(context.Background(), driver.CacheConfig{Name: "c1"})
	require.NoError(t, err)

	for _, name := range []string{
		"CPUUtilization", "EngineCPUUtilization", "CurrConnections", "CacheHits", "CacheMisses",
		"Evictions", "BytesUsedForCache", "NetworkBytesIn", "NetworkBytesOut",
	} {
		assert.NotEmpty(t, readNodeMetric(t, cw, fc, name, "c1").Values, name)
	}

	assert.Empty(t, readNodeMetric(t, cw, fc, "ReplicationLag", "c1").Values, "a standalone node has no replication lag")
	assert.Empty(t, readNodeMetric(t, cw, fc, "SetCommands", "c1").Values, "no fake command-name metrics")
}

func TestReplicationGroupMetricsPerMember(t *testing.T) {
	ctx := context.Background()
	m, cw, fc := newMonitoredMock()
	createClustered(t, m, "rg", 2, 1)

	assert.NotEmpty(t, readNodeMetric(t, cw, fc, "CPUUtilization", "rg-0001-001").Values)
	assert.NotEmpty(t, readNodeMetric(t, cw, fc, "ReplicationLag", "rg-0002-002").Values, "replica publishes lag")
	assert.Empty(t, readNodeMetric(t, cw, fc, "ReplicationLag", "rg-0001-001").Values, "primary does not")

	// Scaling out publishes the new members.
	_, err := m.ModifyReplicationGroupShardConfiguration(ctx, "rg", &driver.ShardConfigChange{NodeGroupCount: 3})
	require.NoError(t, err)
	assert.NotEmpty(t, readNodeMetric(t, cw, fc, "CurrConnections", "rg-0003-001").Values)

	// Deleting zeroes them.
	fc.Advance(time.Minute)
	require.NoError(t, m.DeleteReplicationGroup(ctx, "rg", driver.DeleteReplicationGroupOptions{}))

	res := readNodeMetric(t, cw, fc, "CurrConnections", "rg-0001-001")
	assert.InDelta(t, 0, res.Values[len(res.Values)-1], 0.0001)
}

func TestDataPlaneMetrics(t *testing.T) {
	ctx := context.Background()
	m, cw, fc := newMonitoredMock()
	createTestCache(t, m, "c")

	require.NoError(t, m.Set(ctx, "c", "k", []byte("v"), 0))
	_, err := m.Get(ctx, "c", "k")
	require.NoError(t, err)
	_, _ = m.Get(ctx, "c", "missing")

	assert.NotEmpty(t, readNodeMetric(t, cw, fc, "CacheMisses", "c").Values)
	assert.NotEmpty(t, readNodeMetric(t, cw, fc, "CurrItems", "c").Values)
}

func TestEventsRecordedAndFiltered(t *testing.T) {
	ctx := context.Background()
	m, fc := newTestMock()

	createTestCache(t, m, "c1")
	fc.Advance(2 * time.Hour)
	_, err := m.RebootCache(ctx, "c1", nil)
	require.NoError(t, err)

	// Default window is the last hour.
	events, err := m.DescribeEvents(ctx, &driver.EventFilter{})
	require.NoError(t, err)
	require.Len(t, events, 2)
	assert.Equal(t, "Cache node 0001 shutdown", events[0].Message)
	assert.Equal(t, "Cache node 0001 restarted", events[1].Message)
	assert.Equal(t, "cache-cluster", events[0].SourceType)

	events, _ = m.DescribeEvents(ctx, &driver.EventFilter{Window: 3 * time.Hour})
	assert.Len(t, events, 4)

	events, _ = m.DescribeEvents(ctx, &driver.EventFilter{Window: 3 * time.Hour, SourceType: "replication-group"})
	assert.Empty(t, events)

	events, _ = m.DescribeEvents(ctx, &driver.EventFilter{Window: 3 * time.Hour, SourceID: "c1", SourceType: "cache-cluster"})
	assert.Len(t, events, 4)

	// Events older than 14 days are gone.
	fc.Advance(15 * 24 * time.Hour)

	events, _ = m.DescribeEvents(ctx, &driver.EventFilter{Window: 20 * 24 * time.Hour})
	assert.Empty(t, events)
}

func TestMetricsQueryableByClusterIdAlone(t *testing.T) {
	ctx := context.Background()
	m, cw, fc := newMonitoredMock()

	_, err := m.CreateCache(ctx, driver.CacheConfig{Name: "c1"})
	require.NoError(t, err)
	createClustered(t, m, "rg", 1, 1)

	for _, tc := range []struct {
		name string
		dims map[string]string
	}{
		{"cluster only", map[string]string{"CacheClusterId": "c1"}},
		{"cluster and node", map[string]string{"CacheClusterId": "c1", "CacheNodeId": "0001"}},
		{"member cluster only", map[string]string{"CacheClusterId": "rg-0001-002"}},
		{"member cluster and node", map[string]string{"CacheClusterId": "rg-0001-002", "CacheNodeId": "0001"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, metric := range []string{"CPUUtilization", "CurrConnections"} {
				res, err := cw.GetMetricData(ctx, mondriver.GetMetricInput{
					Namespace: "AWS/ElastiCache", MetricName: metric, Dimensions: tc.dims,
					StartTime: fc.Now().Add(-time.Hour), EndTime: fc.Now().Add(time.Minute), Period: 60, Stat: "Average",
				})
				require.NoError(t, err)
				assert.NotEmpty(t, res.Values, metric)
			}
		})
	}

	names, err := cw.ListMetrics(ctx, "AWS/ElastiCache")
	require.NoError(t, err)
	assert.Contains(t, names, "CPUUtilization")
}
