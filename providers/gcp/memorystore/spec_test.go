package memorystore

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cache/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRedisConfigValues(t *testing.T) {
	tests := []struct {
		key, value, version string
		ok                  bool
	}{
		{"maxmemory-policy", "allkeys-lru", redis40, true},
		{"maxmemory-policy", "allkeys-lfu", redis40, true},
		{"maxmemory-policy", "allkeys-lfu", "REDIS_3_2", false},
		{"maxmemory-policy", "bogus", redis70, false},
		{"activedefrag", "yes", redis70, true},
		{"activedefrag", "banana", redis70, false},
		{"timeout", "0", redis70, true},
		{"timeout", "-1", redis70, false},
		{"stream-node-max-bytes", "0", redis70, false},
		{"databases", "16", redis70, true},
		{"databases", "101", redis70, false},
		{"maxmemory-gb", "3.5", redis70, true},
		{"maxmemory-gb", "5", redis70, false},
		{"maxmemory-gb", "1", "REDIS_3_2", false},
		{"notify-keyspace-events", "Ex", redis70, true},
		{"notify-keyspace-events", "", redis70, false},
		{"save", "60 1", redis70, false},
	}

	for _, tc := range tests {
		err := checkRedisConfig(tc.key, tc.value, 4, tc.version)
		assert.Equal(t, tc.ok, err == nil, "%s=%q on %s: %v", tc.key, tc.value, tc.version, err)
	}
}

func TestRedisConfigOnlyChangedKeysChecked(t *testing.T) {
	old := &driver.RedisSpec{MemorySizeGB: 1, RedisConfigs: map[string]string{"databases": "16", "lazyfree-lazy-eviction": "yes"}}

	// Keys that do not change are not re-checked, even ones the version would refuse.
	spec := &driver.RedisSpec{MemorySizeGB: 1, RedisConfigs: map[string]string{
		"databases": "16", "lazyfree-lazy-eviction": "yes", "timeout": "30",
	}}
	require.NoError(t, checkRedisConfigs(spec, old, legacyRedisVersion))

	spec.RedisConfigs["databases"] = "8"
	assert.True(t, errors.IsInvalidArgument(checkRedisConfigs(spec, old, legacyRedisVersion)))
}

func TestResolvePersistence(t *testing.T) {
	now := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)

	p, err := resolvePersistence(nil, nil, now)
	require.NoError(t, err)
	assert.Equal(t, persistenceDisabled, p.Mode)

	p, err = resolvePersistence(&driver.RedisPersistence{Mode: persistenceRDB}, nil, now)
	require.NoError(t, err)
	assert.Equal(t, &driver.RedisPersistence{Mode: persistenceRDB, SnapshotPeriod: defaultSnapshotEvery,
		SnapshotStartTime: "2025-01-01T00:00:00Z"}, p)

	old := &driver.RedisSpec{Persistence: p}
	p, err = resolvePersistence(&driver.RedisPersistence{Mode: persistenceRDB, SnapshotPeriod: "ONE_HOUR"}, old, now.Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, "2025-01-01T00:00:00Z", p.SnapshotStartTime, "start time carries over")

	for _, bad := range []driver.RedisPersistence{
		{Mode: "AOF"},
		{Mode: persistenceRDB, SnapshotPeriod: "TWO_DAYS"},
		{Mode: persistenceRDB, SnapshotStartTime: "tomorrow"},
	} {
		_, err := resolvePersistence(&bad, nil, now)
		assert.True(t, errors.IsInvalidArgument(err), "%+v: %v", bad, err)
	}
}

func TestSecondaryIPRangeRules(t *testing.T) {
	m, _ := newTestMock()
	ctx := context.Background()

	ha := &driver.RedisSpec{MemorySizeGB: 5}
	_, err := m.CreateCache(ctx, driver.CacheConfig{Name: "ha", NodeType: tierStandardHA, Redis: ha})
	require.NoError(t, err)

	_, err = m.UpdateCache(ctx, driver.CacheConfig{Name: "ha", Redis: &driver.RedisSpec{
		MemorySizeGB: 5, ReplicaCount: 1, SecondaryIPRange: "auto",
	}})
	assert.True(t, errors.IsInvalidArgument(err), "range without enabling: %v", err)

	_, err = m.UpdateCache(ctx, driver.CacheConfig{Name: "ha", Redis: &driver.RedisSpec{
		MemorySizeGB: 5, ReplicaCount: 1, ReadReplicasMode: readReplicasEnabled,
	}})
	assert.True(t, errors.IsInvalidArgument(err), "enabling without range: %v", err)

	info, err := m.UpdateCache(ctx, driver.CacheConfig{Name: "ha", Redis: &driver.RedisSpec{
		MemorySizeGB: 5, ReplicaCount: 1, ReadReplicasMode: readReplicasEnabled, SecondaryIPRange: "auto",
	}})
	require.NoError(t, err)
	assert.Equal(t, "auto", info.Redis.SecondaryIPRange)
}

func TestRestoreLegacyInstances(t *testing.T) {
	m, _ := newTestMock()
	ctx := context.Background()

	legacy := func(tier string, tags map[string]string) map[string]any {
		return map[string]any{"info": driver.CacheInfo{Name: "x", NodeType: tier, Engine: engineRedis, Status: stateReady, Tags: tags}}
	}

	snap, err := json.Marshal(map[string]any{"caches": map[string]any{
		"v72":  legacy(tierStandardHA, map[string]string{legacyVersionTag: "REDIS_7_2", legacyMemoryTag: "5", "env": "dev"}),
		"ha2":  legacy(tierStandardHA, map[string]string{legacyMemoryTag: "5", legacyReplicaCountTag: "2"}),
		"rr9":  legacy(tierStandardHA, map[string]string{legacyMemoryTag: "999", legacyReplicaCountTag: "9", legacyReadReplicasTag: readReplicasEnabled}),
		"m1":   legacy("M1", map[string]string{legacyAuthTag: "true", legacyConfigsTag: `{"timeout":"30"}`}),
		"bsc2": legacy(tierBasic, map[string]string{legacyReplicaCountTag: "2", legacyReadReplicasTag: readReplicasEnabled}),
	}})
	require.NoError(t, err)
	require.NoError(t, m.Restore(ctx, snap))

	want := map[string]struct {
		version, mode string
		memory, count int
	}{
		"v72":  {"REDIS_7_2", readReplicasDisabled, 5, 1},
		"ha2":  {legacyRedisVersion, readReplicasDisabled, 5, 1},
		"rr9":  {legacyRedisVersion, readReplicasEnabled, maxMemoryGB, maxReadReplicas},
		"m1":   {legacyRedisVersion, readReplicasDisabled, 1, 0},
		"bsc2": {legacyRedisVersion, readReplicasDisabled, 1, 0},
	}

	for name, w := range want {
		info, err := m.GetCache(ctx, name)
		require.NoError(t, err)
		assert.Equal(t, w.version, info.EngineVersion, name)
		assert.Equal(t, w.mode, info.Redis.ReadReplicasMode, name)
		assert.Equal(t, w.memory, info.Redis.MemorySizeGB, name)
		assert.Equal(t, w.count, info.Redis.ReplicaCount, name)
	}

	m1, err := m.GetCache(ctx, "m1")
	require.NoError(t, err)
	assert.Equal(t, tierBasic, m1.NodeType)
	assert.True(t, m1.AuthTokenEnabled)
	assert.NotEmpty(t, m1.PrimaryKey)
	assert.Equal(t, map[string]string{"timeout": "30"}, m1.Redis.RedisConfigs)
	assert.Empty(t, m1.Tags)

	v72, err := m.GetCache(ctx, "v72")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"env": "dev"}, v72.Tags)

	_, err = m.UpgradeRedisVersion(ctx, "v72", "REDIS_7_0")
	assert.True(t, errors.IsInvalidArgument(err), "downgrade: %v", err)

	_, err = m.UpdateCache(ctx, driver.CacheConfig{Name: "ha2", Tags: map[string]string{"env": "dev"}})
	require.NoError(t, err)
}
