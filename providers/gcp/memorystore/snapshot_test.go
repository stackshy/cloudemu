package memorystore

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/cache/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSnapshotRoundTripMemorystore proves the mock serializes every cache and
// its stored items and restores them into a fresh mock identity-preservingly:
// re-snapshotting yields byte-identical JSON and a value written before the
// snapshot is readable after the restore under its original cache/key.
func TestSnapshotRoundTripMemorystore(t *testing.T) {
	ctx := context.Background()
	src, _ := newTestMock()

	if _, err := src.CreateCache(ctx, driver.CacheConfig{Name: "c1", Engine: "redis"}); err != nil {
		t.Fatalf("CreateCache: %v", err)
	}

	if err := src.Set(ctx, "c1", "greeting", []byte("hello"), 0); err != nil {
		t.Fatalf("Set: %v", err)
	}

	data, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	dst, _ := newTestMock()
	if err := dst.Restore(ctx, data); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	data2, err := snapshottest.Take(ctx, dst, snapshot.Options{IncludeBodies: true})
	if err != nil {
		t.Fatalf("re-Snapshot: %v", err)
	}

	if string(data.State) != string(data2.State) {
		t.Fatalf("snapshot not stable across restore:\n%s\nvs\n%s", data.State, data2.State)
	}

	item, err := dst.Get(ctx, "c1", "greeting")
	if err != nil {
		t.Fatalf("Get after restore: %v", err)
	}

	if item == nil || string(item.Value) != "hello" {
		t.Fatalf("restored item = %+v, want value hello", item)
	}
}

// TestSnapshotEmptyMemorystore confirms a fresh mock snapshots and restores cleanly.
func TestSnapshotEmptyMemorystore(t *testing.T) {
	ctx := context.Background()
	src, _ := newTestMock()

	data, err := snapshottest.Take(ctx, src, snapshot.Options{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	dst, _ := newTestMock()
	if err := dst.Restore(ctx, data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
}

// TestRestoreShortKeys checks that an instance from a snapshot that keyed it by
// its short id answers to its full resource name, and the id is free elsewhere.
func TestRestoreShortKeys(t *testing.T) {
	m, _ := newTestMock()
	ctx := context.Background()

	snap, err := json.Marshal(map[string]any{"caches": map[string]any{"c": map[string]any{"info": driver.CacheInfo{
		Name: "projects/test-project/instances/c", NodeType: tierBasic, Engine: engineRedis, Status: stateReady,
		Scope: scope.Scope{Project: "p1"}, Tags: map[string]string{driver.RedisLocationTag: "us-east1"},
	}}}})
	require.NoError(t, err)
	require.NoError(t, m.Restore(ctx, snapshot.Segment{State: snap}))

	_, err = m.GetCache(ctx, "projects/p1/locations/us-east1/instances/c")
	require.NoError(t, err)

	createTestCache(t, m, "projects/p1/locations/us-west1/instances/c")
}

// TestRestoreSettingsTags checks that settings an older snapshot kept in tags
// survive, and that its TLS instance gets the port and CA it was saved without.
func TestRestoreSettingsTags(t *testing.T) {
	m, _ := newTestMock()
	ctx := context.Background()

	snap, err := json.Marshal(map[string]any{"caches": map[string]any{"c": map[string]any{"info": driver.CacheInfo{
		Name: "x", NodeType: tierBasic, Engine: engineRedis, Status: stateReady, Endpoint: "10.0.0.3:6379",
		Redis: &driver.RedisSpec{MemorySizeGB: 1},
		Tags: map[string]string{
			transitEncryptionTag: transitServerAuthentication, reservedRangeTag: "10.0.0.0/29",
			driver.RedisNetworkTag: "my-vpc", driver.RedisConnectModeTag: "DIRECT_PEERING", "env": "dev",
		},
	}}}})
	require.NoError(t, err)
	require.NoError(t, m.Restore(ctx, snapshot.Segment{State: snap}))

	info, err := m.GetCache(ctx, "c")
	require.NoError(t, err)
	assert.Equal(t, transitServerAuthentication, info.Redis.TransitEncryptionMode)
	assert.Equal(t, "10.0.0.0/29", info.Redis.ReservedIPRange)
	assert.Equal(t, "my-vpc", info.Redis.AuthorizedNetwork)
	assert.Equal(t, "DIRECT_PEERING", info.Redis.ConnectMode)
	assert.Equal(t, "10.0.0.3:6378", info.Endpoint)
	assert.Len(t, info.ServerCACerts, 1)
	assert.Equal(t, map[string]string{"env": "dev"}, info.Tags)
}

func TestRestorePrefersRedisSpec(t *testing.T) {
	ctx := t.Context()
	src, _ := newTestMock()
	created, err := src.CreateCache(ctx, driver.CacheConfig{
		Name: "c", NodeType: tierBasic,
		Redis: &driver.RedisSpec{MemorySizeGB: 1, AuthorizedNetwork: "new-vpc"},
		Tags:  map[string]string{driver.RedisNetworkTag: "old-vpc"},
	})
	require.NoError(t, err)
	require.Equal(t, "new-vpc", created.Redis.AuthorizedNetwork)

	data, err := snapshottest.Take(ctx, src, snapshot.Options{})
	require.NoError(t, err)
	dst, _ := newTestMock()
	require.NoError(t, dst.Restore(ctx, data))

	info, err := dst.GetCache(ctx, "c")
	require.NoError(t, err)
	assert.Equal(t, "new-vpc", info.Redis.AuthorizedNetwork)
	assert.NotContains(t, info.Tags, driver.RedisNetworkTag)
}
