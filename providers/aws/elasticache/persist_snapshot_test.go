package elasticache

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/cache/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSnapshotRoundTripElastiCache proves a persist snapshot/restore round-trip
// preserves a cache cluster and its stored key→value entries.
func TestSnapshotRoundTripElastiCache(t *testing.T) {
	ctx := context.Background()
	src, _ := newTestMock()

	_, err := src.CreateCache(ctx, driver.CacheConfig{Name: "c1", Engine: "redis"})
	require.NoError(t, err)
	require.NoError(t, src.Set(ctx, "c1", "k", []byte("v"), 0))

	raw, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	require.NoError(t, err)

	dst, _ := newTestMock()
	require.NoError(t, dst.Restore(ctx, raw))

	item, err := dst.Get(ctx, "c1", "k")
	require.NoError(t, err)
	assert.Equal(t, []byte("v"), item.Value)
}

// TestSnapshotKeepsReplicationGroupTags checks a replication group's create-time
// tags survive a restore and go away with the group.
func TestSnapshotKeepsReplicationGroupTags(t *testing.T) {
	ctx := context.Background()
	src, _ := newTestMock()
	cfg := driver.ReplicationGroupConfig{ID: "rg", Description: "d", Tags: map[string]string{"env": "prod"}}

	_, err := src.CreateReplicationGroup(ctx, cfg)
	require.NoError(t, err)

	raw, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	require.NoError(t, err)

	dst, _ := newTestMock()
	require.NoError(t, dst.Restore(ctx, raw))

	groups, err := dst.DescribeReplicationGroups(ctx, []string{"rg"})
	require.NoError(t, err)
	require.Len(t, groups, 1)

	tags, err := dst.ListTags(ctx, groups[0].ARN)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"env": "prod"}, tags)

	require.NoError(t, dst.DeleteReplicationGroup(ctx, "rg", driver.DeleteReplicationGroupOptions{}))

	cfg.Tags = nil
	_, err = dst.CreateReplicationGroup(ctx, cfg)
	require.NoError(t, err)

	tags, err = dst.ListTags(ctx, groups[0].ARN)
	require.NoError(t, err)
	assert.Empty(t, tags, "a new group must not inherit the deleted group's tags")
}

// TestDeleteCacheDropsTags checks a cluster's tags go away with it, so a new
// cluster of the same name starts clean.
func TestDeleteCacheDropsTags(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	info, err := m.CreateCache(ctx, driver.CacheConfig{Name: "c", Tags: map[string]string{"env": "prod"}})
	require.NoError(t, err)
	require.NoError(t, m.DeleteCache(ctx, "c"))

	_, err = m.CreateCache(ctx, driver.CacheConfig{Name: "c"})
	require.NoError(t, err)

	tags, err := m.ListTags(ctx, info.ARN)
	require.NoError(t, err)
	assert.Empty(t, tags)
}
