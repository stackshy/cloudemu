package memorystore

import (
	"context"
	"encoding/json"
	"net/netip"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/gcp/vpc"
	"github.com/stackshy/cloudemu/v2/services/cache/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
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
		{"timeout", "120", redis70, true},
		{"timeout", "119", redis70, false},
		{"timeout", "-1", redis70, false},
		{"stream-node-max-bytes", "0", redis70, true},
		{"stream-node-max-entries", "0", redis70, true},
		{"stream-node-max-entries", "-1", redis70, false},
		{"lfu-decay-time", "1", redis70, true},
		{"lfu-log-factor", "0", redis70, false},
		{"databases", "1", redis70, true},
		{"databases", "100", redis70, true},
		{"databases", "101", redis70, false},
		{"maxmemory-gb", "3.5", redis70, true},
		{"maxmemory-gb", "0.8", redis70, true},
		{"maxmemory-gb", "0.7", redis70, false},
		{"maxmemory-gb", "5", redis70, false},
		{"maxmemory-gb", "1", "REDIS_3_2", false},
		{"notify-keyspace-events", "", redis70, true},
		{"notify-keyspace-events", "KEA", redis70, true},
		{"notify-keyspace-events", "Q", redis70, false},
		{"maxmemory-clients", "0%", redis70, true},
		{"maxmemory-clients", "100%", redis70, true},
		{"maxmemory-clients", "101%", redis70, false},
		{"maxmemory-clients", "10", redis70, false},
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
		"databases": "16", "lazyfree-lazy-eviction": "yes", "timeout": "300",
	}}
	require.NoError(t, checkRedisConfigs(spec, old, legacyRedisVersion))

	spec.RedisConfigs["databases"] = "8"
	assert.True(t, errors.IsInvalidArgument(checkRedisConfigs(spec, old, legacyRedisVersion)))
}

func TestResolvePersistence(t *testing.T) {
	now := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)

	p, err := resolvePersistence(nil, nil, redis70, now)
	require.NoError(t, err)
	assert.Equal(t, persistenceDisabled, p.Mode)

	p, err = resolvePersistence(&driver.RedisPersistence{Mode: persistenceRDB}, nil, redis70, now)
	require.NoError(t, err)
	assert.Equal(t, &driver.RedisPersistence{Mode: persistenceRDB, SnapshotPeriod: defaultSnapshotEvery,
		SnapshotStartTime: "2025-01-01T00:00:00Z"}, p)

	old := &driver.RedisSpec{Persistence: p}
	p, err = resolvePersistence(&driver.RedisPersistence{Mode: persistenceRDB, SnapshotPeriod: "ONE_HOUR"}, old, redis40, now.Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, "2025-01-01T00:00:00Z", p.SnapshotStartTime, "start time carries over, and stored RDB is not checked again")

	for _, bad := range []driver.RedisPersistence{
		{Mode: "AOF"},
		{Mode: persistenceRDB, SnapshotPeriod: "TWO_DAYS"},
		{Mode: persistenceRDB, SnapshotStartTime: "tomorrow"},
	} {
		_, err := resolvePersistence(&bad, nil, redis70, now)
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
	allocated := info.Redis.SecondaryIPRange
	assert.Regexp(t, `^10\.\d+\.\d+\.16/28$`, allocated)

	// "auto" again keeps the allocated range; a CIDR smaller than /28 is refused.
	info, err = m.UpdateCache(ctx, driver.CacheConfig{Name: "ha", Redis: &driver.RedisSpec{
		MemorySizeGB: 6, ReplicaCount: 1, ReadReplicasMode: readReplicasEnabled, SecondaryIPRange: "auto",
	}})
	require.NoError(t, err)
	assert.Equal(t, allocated, info.Redis.SecondaryIPRange)

	for _, tc := range []struct {
		value, mode string
		ok          bool
	}{
		{"10.0.0.0/28", "", true},
		{"10.0.0.0/29", "", false},
		{"10.0.0.0/99", "", false},
		{"my-allocated-range", "", false},
		{"my-allocated-range", privateServiceAccess, true},
		{"10.0.0.0/29", privateServiceAccess, false},
	} {
		err := checkRange("secondaryIpRange", tc.value, tc.mode, replicaPrefix)
		assert.Equal(t, tc.ok, err == nil, "%+v: %v", tc, err)
	}
}

// TestRangesAvoidSubnets checks requested and picked ranges against the subnets
// of the authorized network.
func TestRangesAvoidSubnets(t *testing.T) {
	m, _ := newTestMock()
	ctx := context.Background()
	net := vpc.New(m.opts)
	m.SetNetworking(net)

	network, err := net.CreateVPC(ctx, netdriver.VPCConfig{
		CIDRBlock: "10.0.0.0/8", Tags: map[string]string{netdriver.GCPNetworkNameTag: "my-vpc"},
	})
	require.NoError(t, err)

	// Leaves 10.128.0.0/9 to the instances.
	_, err = net.CreateSubnet(ctx, netdriver.SubnetConfig{VPCID: network.ID, CIDRBlock: "10.0.0.0/9"})
	require.NoError(t, err)

	create := func(name, authorizedNetwork, reserved, secondary string) (*driver.CacheInfo, error) {
		return m.CreateCache(ctx, driver.CacheConfig{Name: name, NodeType: tierStandardHA, Redis: &driver.RedisSpec{
			MemorySizeGB: 5, ReservedIPRange: reserved, SecondaryIPRange: secondary, AuthorizedNetwork: authorizedNetwork,
		}})
	}

	const path = "projects/test-project/global/networks/my-vpc"

	for _, ref := range []string{"my-vpc", path, "https://www.googleapis.com/compute/v1/" + path} {
		_, err = create("bad", ref, "10.1.0.0/28", "")
		assert.True(t, errors.IsInvalidArgument(err), "reserved range on %s: %v", ref, err)
		assert.ErrorContains(t, err, `reservedIpRange "10.1.0.0/28" overlaps 10.0.0.0/9`)
	}

	_, err = create("bad", "my-vpc", "", "10.1.0.0/28")
	assert.True(t, errors.IsInvalidArgument(err), "secondary range: %v", err)

	_, err = create("other", "other-vpc", "10.1.0.0/28", "")
	require.NoError(t, err, "a subnet of another network does not count")

	subnet := netip.MustParsePrefix("10.0.0.0/9")

	for i := range 20 {
		name := "c" + strconv.Itoa(i)

		info, err := create(name, "my-vpc", "", "auto")
		require.NoError(t, err)
		assert.False(t, subnet.Overlaps(netip.MustParsePrefix(info.Redis.ReservedIPRange)), info.Redis.ReservedIPRange)
		assert.False(t, subnet.Overlaps(netip.MustParsePrefix(info.Redis.SecondaryIPRange)), info.Redis.SecondaryIPRange)
	}

	_, err = m.UpdateCache(ctx, driver.CacheConfig{Name: "c0", Redis: &driver.RedisSpec{
		MemorySizeGB: 5, ReplicaCount: 1, ReadReplicasMode: readReplicasEnabled, SecondaryIPRange: "10.1.0.0/28",
	}})
	assert.True(t, errors.IsInvalidArgument(err), "secondary range on update: %v", err)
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
		"ha2":  {legacyRedisVersion, readReplicasDisabled, 5, 2},
		"rr9":  {legacyRedisVersion, readReplicasEnabled, 999, 9},
		"m1":   {legacyRedisVersion, readReplicasDisabled, 1, 0},
		"bsc2": {legacyRedisVersion, readReplicasEnabled, 1, 2},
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

// TestFreeBlock checks that a taken block is skipped and the search wraps
// around to the last one that is free.
func TestFreeBlock(t *testing.T) {
	first, err := freeBlock("c", primaryOffset, instancePrefix, nil)
	require.NoError(t, err)

	next, err := freeBlock("c", primaryOffset, instancePrefix, []netip.Prefix{first})
	require.NoError(t, err)
	assert.False(t, next.Overlaps(first))

	used := []netip.Prefix{netip.MustParsePrefix("10.128.0.0/9"), netip.MustParsePrefix("10.0.0.0/9")}
	_, err = freeBlock("c", primaryOffset, instancePrefix, used)
	assert.Equal(t, errors.ResourceExhausted, errors.GetCode(err))
}

// TestConcurrentCreatesGetOwnRanges checks that creates in flight do not hand
// out the same addresses.
func TestConcurrentCreatesGetOwnRanges(t *testing.T) {
	m, _ := newTestMock()
	ctx := context.Background()

	const creates = 200

	var wg sync.WaitGroup
	for i := range creates {
		wg.Add(1)

		go func() {
			defer wg.Done()

			_, err := m.CreateCache(ctx, driver.CacheConfig{Name: "c" + strconv.Itoa(i)})
			assert.NoError(t, err)
		}()
	}

	wg.Wait()

	infos, err := m.ListCaches(ctx, scope.Scope{})
	require.NoError(t, err)

	seen := map[string]bool{}
	for i := range infos {
		seen[infos[i].Redis.ReservedIPRange] = true
	}

	assert.Len(t, seen, creates)
}
