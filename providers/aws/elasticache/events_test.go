package elasticache

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cache/driver"
)

func eventMessages(t *testing.T, m *Mock, sourceType, id string) []string {
	t.Helper()

	evs, err := m.DescribeEvents(context.Background(), &driver.EventFilter{SourceType: sourceType, SourceID: id})
	require.NoError(t, err)

	out := make([]string, 0, len(evs))
	for _, e := range evs {
		out = append(out, e.Message)
	}

	return out
}

func TestEventsClusterCreateModifyReboot(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	_, err := m.CreateCache(ctx, driver.CacheConfig{Name: "mc", Engine: "memcached", NumCacheNodes: 2})
	require.NoError(t, err)

	assert.Equal(t, []string{
		"Cache cluster created",
		"Added cache node 0001 in availability zone us-east-1a",
		"Added cache node 0002 in availability zone us-east-1a",
	}, eventMessages(t, m, sourceCacheCluster, "mc"))

	_, err = m.ModifyCache(ctx, driver.ModifyCacheConfig{Name: "mc", NumCacheNodes: 3})
	require.NoError(t, err)
	_, err = m.ModifyCache(ctx, driver.ModifyCacheConfig{Name: "mc", NumCacheNodes: 1})
	require.NoError(t, err)
	_, err = m.RebootCache(ctx, "mc")
	require.NoError(t, err)

	got := eventMessages(t, m, sourceCacheCluster, "mc")[3:]
	assert.Equal(t, []string{
		"Increasing number of requested nodes",
		"Added cache node 0003 in availability zone us-east-1a",
		"Finished modifying number of nodes from 2 to 3",
		"Removed cache node 0003 in availability zone us-east-1a",
		"Removed cache node 0002 in availability zone us-east-1a",
		"Finished modifying number of nodes from 3 to 1",
		"Cache node 0001 shutdown",
		"Cache node 0001 restarted",
	}, got)

	// A modify that leaves the node count alone logs nothing.
	_, err = m.ModifyCache(ctx, driver.ModifyCacheConfig{Name: "mc", NodeType: "cache.t3.small"})
	require.NoError(t, err)
	assert.Len(t, eventMessages(t, m, sourceCacheCluster, "mc"), 11)

	require.NoError(t, m.DeleteCache(ctx, "mc"))
	assert.Equal(t, "Cache cluster deleted", eventMessages(t, m, sourceCacheCluster, "mc")[11])
}

func TestEventsRebootNamedNodes(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	_, err := m.CreateCache(ctx, driver.CacheConfig{Name: "mc", Engine: "memcached", NumCacheNodes: 3})
	require.NoError(t, err)

	_, err = m.RebootCache(ctx, "mc", "0002")
	require.NoError(t, err)

	got := eventMessages(t, m, sourceCacheCluster, "mc")
	assert.Equal(t, []string{"Cache node 0002 shutdown", "Cache node 0002 restarted"}, got[len(got)-2:])

	_, err = m.RebootCache(ctx, "mc", "0004")
	assert.Equal(t, driver.FaultInvalidParameterValue, cerrors.ReasonOf(err))
	assert.Len(t, eventMessages(t, m, sourceCacheCluster, "mc"), len(got))

	// A repeated id reboots the node once.
	_, err = m.RebootCache(ctx, "mc", "0001", "0001")
	require.NoError(t, err)

	got = eventMessages(t, m, sourceCacheCluster, "mc")
	assert.Equal(t, []string{"Cache node 0001 shutdown", "Cache node 0001 restarted"}, got[len(got)-2:])
	assert.NotEqual(t, "Cache node 0001 shutdown", got[len(got)-3])
}

func TestEventsMemcachedRemoveNamedNodes(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	_, err := m.CreateCache(ctx, driver.CacheConfig{Name: "mc", Engine: "memcached", NumCacheNodes: 3})
	require.NoError(t, err)

	bad := []driver.ModifyCacheConfig{
		{Name: "mc", NumCacheNodes: 1, CacheNodeIDsToRemove: []string{"0001"}},
		{Name: "mc", NumCacheNodes: 2, CacheNodeIDsToRemove: []string{"0009"}},
		{Name: "mc", NumCacheNodes: 1, CacheNodeIDsToRemove: []string{"0001", "0001"}},
		{Name: "mc", NumCacheNodes: 4, CacheNodeIDsToRemove: []string{"0001"}},
		{Name: "mc", CacheNodeIDsToRemove: []string{"0001"}},
	}
	for _, cfg := range bad {
		_, err = m.ModifyCache(ctx, cfg)
		assert.Equal(t, driver.FaultInvalidParameterValue, cerrors.ReasonOf(err), "%+v", cfg)
	}

	info, err := m.ModifyCache(ctx, driver.ModifyCacheConfig{Name: "mc", NumCacheNodes: 1, CacheNodeIDsToRemove: []string{"0001", "0003"}})
	require.NoError(t, err)
	assert.Equal(t, 1, info.NumCacheNodes)
	assert.Equal(t, []string{"0002"}, info.CacheNodeIDs)

	info, err = m.ModifyCache(ctx, driver.ModifyCacheConfig{Name: "mc", NumCacheNodes: 2})
	require.NoError(t, err)
	assert.Equal(t, []string{"0002", "0003"}, info.CacheNodeIDs)

	_, err = m.RebootCache(ctx, "mc", "0001")
	assert.Equal(t, driver.FaultInvalidParameterValue, cerrors.ReasonOf(err))

	got := eventMessages(t, m, sourceCacheCluster, "mc")[4:]
	assert.Equal(t, []string{
		"Removed cache node 0001 in availability zone us-east-1a",
		"Removed cache node 0003 in availability zone us-east-1a",
		"Finished modifying number of nodes from 3 to 1",
		"Increasing number of requested nodes",
		"Added cache node 0003 in availability zone us-east-1a",
		"Finished modifying number of nodes from 1 to 2",
	}, got)
}

func TestEventsReplicationGroupLifecycle(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	_, err := m.CreateReplicationGroup(ctx, driver.ReplicationGroupConfig{
		ID: "rg", Description: "d", NumCacheNodes: 2, AutomaticFailoverEnabled: true,
	})
	require.NoError(t, err)

	assert.Equal(t, []string{
		"Replication group rg created",
		"Automatic failover has been turned on for replication group rg",
	}, eventMessages(t, m, sourceReplicationGroup, "rg"))
	assert.Equal(t, []string{
		"Cache cluster created",
		"Added cache node 0001 in availability zone us-east-1b",
	}, eventMessages(t, m, sourceCacheCluster, "rg-002"))

	// Members added later get the same creation events as the originals.
	_, err = m.ModifyReplicationGroup(ctx, "rg", 3)
	require.NoError(t, err)
	assert.Equal(t, []string{
		"Cache cluster created",
		"Added cache node 0001 in availability zone us-east-1c",
	}, eventMessages(t, m, sourceCacheCluster, "rg-003"))

	_, err = m.SetReplicaCount(ctx, "rg", &driver.ReplicaCountChange{Increase: true, NewReplicaCount: intp(3)})
	require.NoError(t, err)
	assert.Equal(t, "Cache cluster created", eventMessages(t, m, sourceCacheCluster, "rg-004")[0])

	_, err = m.ModifyReplicationGroup(ctx, "rg", 2)
	require.NoError(t, err)

	// The node-count summary is a cache-cluster event only.
	for _, msg := range eventMessages(t, m, sourceReplicationGroup, "rg") {
		assert.NotContains(t, msg, "Finished modifying number of nodes")
	}

	assert.Contains(t, eventMessages(t, m, sourceCacheCluster, "rg-004"), "Removed cache node 0001 in availability zone us-east-1d")

	_, err = m.CreateSnapshot(ctx, driver.SnapshotConfig{SnapshotName: "s1", ReplicationGroupID: "rg"})
	require.NoError(t, err)
	assert.Contains(t, eventMessages(t, m, sourceReplicationGroup, "rg"),
		"Snapshot succeeded for snapshot with ID 's1' of replication group with ID 'rg'")

	require.NoError(t, m.DeleteReplicationGroup(ctx, "rg", driver.DeleteReplicationGroupOptions{}))

	rgMsgs := eventMessages(t, m, sourceReplicationGroup, "rg")
	assert.Equal(t, "Replication group rg deleted", rgMsgs[len(rgMsgs)-1])
}

func TestEventsClusterSnapshotAndNoFailoverEvent(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	_, err := m.CreateCache(ctx, driver.CacheConfig{Name: "r1", Engine: "redis", NodeType: "cache.t3.micro"})
	require.NoError(t, err)
	_, err = m.CreateSnapshot(ctx, driver.SnapshotConfig{SnapshotName: "snap", CacheClusterID: "r1"})
	require.NoError(t, err)

	msgs := eventMessages(t, m, sourceCacheCluster, "r1")
	assert.Equal(t, "Snapshot succeeded for snapshot with ID 'snap' of cache cluster with ID 'r1'", msgs[len(msgs)-1])

	_, err = m.CreateReplicationGroup(ctx, driver.ReplicationGroupConfig{ID: "plain", Description: "d", NumCacheNodes: 1})
	require.NoError(t, err)
	assert.Equal(t, []string{"Replication group plain created"}, eventMessages(t, m, sourceReplicationGroup, "plain"))
}
