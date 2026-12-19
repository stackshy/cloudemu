package elasticache

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/services/cache/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func messages(evs []driver.Event) []string {
	out := make([]string, 0, len(evs))
	for _, e := range evs {
		out = append(out, e.Message)
	}

	return out
}

func TestDescribeEventsCreateCluster(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	_, err := m.CreateCache(ctx, driver.CacheConfig{Name: "mc", Engine: "memcached", NumCacheNodes: 2})
	require.NoError(t, err)

	evs, marker, err := m.DescribeEvents(ctx, driver.DescribeEventsInput{SourceType: "cache-cluster", SourceIdentifier: "mc"})
	require.NoError(t, err)
	assert.Empty(t, marker)
	assert.Equal(t, []string{
		"Cache cluster created",
		"Added cache node 0001 in availability zone us-east-1a",
		"Added cache node 0002 in availability zone us-east-1a",
	}, messages(evs))
	assert.Equal(t, "cache-cluster", evs[0].SourceType)
	assert.Equal(t, "mc", evs[0].SourceIdentifier)
	assert.False(t, evs[0].Date.IsZero())
}

func TestDescribeEventsModifyAndReboot(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	_, err := m.CreateCache(ctx, driver.CacheConfig{Name: "mc", Engine: "memcached", NumCacheNodes: 1})
	require.NoError(t, err)
	_, err = m.ModifyCache(ctx, driver.ModifyCacheConfig{Name: "mc", NumCacheNodes: 3})
	require.NoError(t, err)
	_, err = m.RebootCache(ctx, "mc")
	require.NoError(t, err)

	evs, _, err := m.DescribeEvents(ctx, driver.DescribeEventsInput{SourceType: "cache-cluster", SourceIdentifier: "mc"})
	require.NoError(t, err)

	got := messages(evs)
	assert.Contains(t, got, "Increasing number of requested nodes")
	assert.Contains(t, got, "Added cache node 0003 in availability zone us-east-1a")
	assert.Contains(t, got, "Finished modifying number of nodes from 1 to 3")
	assert.Equal(t, "Cache node 0003 restarted", got[len(got)-1])
}

func TestDescribeEventsRedisNoRebootEventsAndReplicationGroupMembers(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	_, err := m.CreateCache(ctx, driver.CacheConfig{Name: "r1", Engine: "redis"})
	require.NoError(t, err)
	_, err = m.RebootCache(ctx, "r1")
	require.NoError(t, err)

	evs, _, err := m.DescribeEvents(ctx, driver.DescribeEventsInput{SourceIdentifier: "r1", SourceType: "cache-cluster"})
	require.NoError(t, err)
	assert.Len(t, evs, 2)

	_, err = m.CreateReplicationGroup(ctx, driver.ReplicationGroupConfig{ID: "rg", Description: "d", NumCacheNodes: 2})
	require.NoError(t, err)

	evs, _, err = m.DescribeEvents(ctx, driver.DescribeEventsInput{SourceType: "cache-cluster", SourceIdentifier: "rg-002"})
	require.NoError(t, err)
	assert.Equal(t, "Cache cluster created", evs[0].Message)
}

func TestDescribeEventsFiltersWindowAndPaging(t *testing.T) {
	ctx := context.Background()
	m, fc := newTestMock()

	for i := range 30 {
		m.recordClusterEventf("old", "event %d", i)
	}

	fc.Advance(2 * time.Hour)
	m.recordClusterEventf("new", "fresh")

	evs, _, err := m.DescribeEvents(ctx, driver.DescribeEventsInput{})
	require.NoError(t, err)
	assert.Equal(t, []string{"fresh"}, messages(evs), "default window is the past hour")

	evs, _, err = m.DescribeEvents(ctx, driver.DescribeEventsInput{Duration: 180})
	require.NoError(t, err)
	assert.Len(t, evs, 31)

	page1, marker, err := m.DescribeEvents(ctx, driver.DescribeEventsInput{Duration: 180, MaxRecords: 20})
	require.NoError(t, err)
	require.Len(t, page1, 20)
	require.NotEmpty(t, marker)

	page2, marker2, err := m.DescribeEvents(ctx, driver.DescribeEventsInput{Duration: 180, MaxRecords: 20, Marker: marker})
	require.NoError(t, err)
	assert.Len(t, page2, 11)
	assert.Empty(t, marker2)

	evs, _, err = m.DescribeEvents(ctx, driver.DescribeEventsInput{Duration: 180, SourceType: "cache-cluster", SourceIdentifier: "new"})
	require.NoError(t, err)
	assert.Len(t, evs, 1)

	evs, _, err = m.DescribeEvents(ctx, driver.DescribeEventsInput{Duration: 180, SourceType: "user"})
	require.NoError(t, err)
	assert.Empty(t, evs)
}

func TestDescribeEventsRetentionAndCap(t *testing.T) {
	ctx := context.Background()
	m, fc := newTestMock()

	m.recordClusterEventf("a", "ancient")
	fc.Advance(15 * 24 * time.Hour)
	m.recordClusterEventf("a", "recent")

	evs, _, err := m.DescribeEvents(ctx, driver.DescribeEventsInput{Duration: maxEventDuration, StartTime: fc.Now().Add(-30 * 24 * time.Hour)})
	require.NoError(t, err)
	assert.Equal(t, []string{"recent"}, messages(evs), "older than 14 days is gone")

	for i := range maxEventLog + 5 {
		m.recordClusterEventf("cap", "e%d", i)
	}

	assert.Len(t, m.events.Entries(), maxEventLog)
}

func TestDescribeEventsErrors(t *testing.T) {
	ctx := context.Background()
	m, fc := newTestMock()
	now := fc.Now()

	_, _, err := m.DescribeEvents(ctx, driver.DescribeEventsInput{SourceIdentifier: "x"})
	var f *Fault

	require.ErrorAs(t, err, &f)
	assert.Equal(t, FaultInvalidParameterCombination, f.AWSFault())

	for name, in := range map[string]driver.DescribeEventsInput{
		"bad marker":    {Marker: "!!"},
		"start>end":     {StartTime: now, EndTime: now.Add(-time.Hour)},
		"max records":   {MaxRecords: 5},
		"long duration": {Duration: maxEventDuration + 1},
	} {
		_, _, err := m.DescribeEvents(ctx, in)
		require.Error(t, err, name)
	}
}

func TestEventsPersistRoundTrip(t *testing.T) {
	ctx := context.Background()
	src, _ := newTestMock()

	_, err := src.CreateCache(ctx, driver.CacheConfig{Name: "c1", Engine: "redis"})
	require.NoError(t, err)

	raw, err := src.Snapshot(ctx, true)
	require.NoError(t, err)

	dst, _ := newTestMock()
	require.NoError(t, dst.Restore(ctx, raw))

	evs, _, err := dst.DescribeEvents(ctx, driver.DescribeEventsInput{SourceType: "cache-cluster", SourceIdentifier: "c1"})
	require.NoError(t, err)
	assert.Equal(t, "Cache cluster created", evs[0].Message)
}

func TestDescribeEventsScaleDownRecordsNothing(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	_, err := m.CreateCache(ctx, driver.CacheConfig{Name: "mc", Engine: "memcached", NumCacheNodes: 3})
	require.NoError(t, err)

	before, _, err := m.DescribeEvents(ctx, driver.DescribeEventsInput{SourceType: "cache-cluster", SourceIdentifier: "mc"})
	require.NoError(t, err)

	_, err = m.ModifyCache(ctx, driver.ModifyCacheConfig{Name: "mc", NumCacheNodes: 1})
	require.NoError(t, err)

	after, _, err := m.DescribeEvents(ctx, driver.DescribeEventsInput{SourceType: "cache-cluster", SourceIdentifier: "mc"})
	require.NoError(t, err)
	assert.Equal(t, messages(before), messages(after))
	assert.NotContains(t, messages(after), "Increasing number of requested nodes")
}
