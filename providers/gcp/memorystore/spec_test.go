package memorystore

import (
	"context"
	"net/netip"
	"strconv"
	"strings"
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
	require.NoError(t, checkRedisConfigs(spec, old, redis6x))

	spec.RedisConfigs["databases"] = "8"
	assert.True(t, errors.IsInvalidArgument(checkRedisConfigs(spec, old, redis6x)))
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
		{"10.0.0.0/27", "", false},
		{"10.0.0.0/29", "", false},
		{"10.0.0.0/99", "", false},
		{"my-allocated-range", "", false},
		{"my-allocated-range", privateServiceAccess, true},
		{"10.0.0.0/29", privateServiceAccess, false},
		{"10.0.0.0/28", privateServiceAccess, false},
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

func TestCheckInstanceMask(t *testing.T) {
	m, _ := newTestMock()

	require.NoError(t, m.CheckInstanceMask(t.Context(), []string{"labels", "persistenceConfig", "persistenceConfig.persistenceMode"}))

	for _, f := range []string{"redisVersion", "tier", "persistenceConfig.bad"} {
		assert.ErrorContains(t, m.CheckInstanceMask(t.Context(), []string{"labels", f}), f)
	}
}

// TestReservedRangeRulesPerConnectMode checks what each connect mode takes as
// reservedIpRange: an allocated range name or a CIDR.
func TestReservedRangeRulesPerConnectMode(t *testing.T) {
	m, _ := newTestMock()
	ctx := t.Context()

	for i, tc := range []struct {
		value, mode string
		ok          bool
	}{
		{"10.0.0.0/29", privateServiceAccess, false},
		{"my-allocated-range", privateServiceAccess, true},
		{"10.1.0.0/24", "", true},
		{"my-allocated-range", "", false},
	} {
		_, err := m.CreateCache(ctx, driver.CacheConfig{Name: "c" + strconv.Itoa(i), NodeType: tierBasic,
			Redis: &driver.RedisSpec{MemorySizeGB: 1, ReservedIPRange: tc.value, ConnectMode: tc.mode}})
		assert.Equal(t, tc.ok, err == nil, "%+v: %v", tc, err)
	}
}

// TestPickedRangeAvoidsRequestedSecondary checks that the block cloudemu picks
// does not take the secondary range the same request names.
func TestPickedRangeAvoidsRequestedSecondary(t *testing.T) {
	m, _ := newTestMock()
	ctx := t.Context()

	spec := driver.RedisSpec{MemorySizeGB: 5, ReadReplicasMode: readReplicasEnabled, SecondaryIPRange: "auto"}
	create := func() (*driver.CacheInfo, error) {
		req := spec

		return m.CreateCache(ctx, driver.CacheConfig{Name: "retry", NodeType: tierStandardHA, Redis: &req})
	}

	first, err := create()
	require.NoError(t, err)
	require.NoError(t, m.DeleteCache(ctx, "retry"))

	// The freed primary block of the same name is now asked for as secondary.
	spec.SecondaryIPRange = first.Redis.ReservedIPRange

	info, err := create()
	require.NoError(t, err)
	assert.False(t, netip.MustParsePrefix(info.Redis.ReservedIPRange).Overlaps(
		netip.MustParsePrefix(info.Redis.SecondaryIPRange)), info.Redis.ReservedIPRange)
}

// TestOtherNetworksDoNotUseUpRanges checks that each project's network has its
// own address space.
func TestOtherNetworksDoNotUseUpRanges(t *testing.T) {
	m, _ := newTestMock()
	ctx := t.Context()

	_, err := m.CreateCache(ctx, driver.CacheConfig{Name: "big", NodeType: tierBasic, Scope: scope.Scope{Project: "other"},
		Redis: &driver.RedisSpec{MemorySizeGB: 1, ReservedIPRange: "10.0.0.0/8"}})
	require.NoError(t, err)

	createTestCache(t, m, "mine")

	_, err = m.CreateCache(ctx, driver.CacheConfig{Name: "full", NodeType: tierBasic, Scope: scope.Scope{Project: "other"}})
	assert.Equal(t, errors.ResourceExhausted, errors.GetCode(err), "%v", err)
}

// TestRangesAvoidSecondarySubnetRanges checks the secondary ranges of a subnet
// count as used.
func TestRangesAvoidSecondarySubnetRanges(t *testing.T) {
	m, _ := newTestMock()
	ctx := t.Context()
	net := vpc.New(m.opts)
	m.SetNetworking(net)

	network, err := net.CreateVPC(ctx, netdriver.VPCConfig{
		CIDRBlock: "172.16.0.0/12", Tags: map[string]string{netdriver.GCPNetworkNameTag: "my-vpc"},
	})
	require.NoError(t, err)

	_, err = net.CreateSubnet(ctx, netdriver.SubnetConfig{VPCID: network.ID, CIDRBlock: "172.21.0.0/24",
		Tags: map[string]string{netdriver.GCPSubnetSecondaryTag: `[{"rangeName":"pods","ipCidrRange":"172.22.0.0/24"}]`}})
	require.NoError(t, err)

	for _, spec := range []driver.RedisSpec{
		{MemorySizeGB: 5, AuthorizedNetwork: "my-vpc", ReservedIPRange: "172.22.0.0/29"},
		{MemorySizeGB: 5, AuthorizedNetwork: "my-vpc", SecondaryIPRange: "172.22.0.16/28"},
	} {
		_, err = m.CreateCache(ctx, driver.CacheConfig{Name: "c", NodeType: tierStandardHA, Redis: &spec})
		assert.ErrorContains(t, err, "overlaps 172.22.0.0/24")
	}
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

func TestCreateRejectsBadRequests(t *testing.T) {
	m, _ := newTestMock()
	ctx := t.Context()
	region := map[string]string{driver.RedisLocationTag: "us-central1"}
	tagged := func(tag, value string) map[string]string {
		return map[string]string{driver.RedisLocationTag: "us-central1", tag: value}
	}

	tooMany := map[string]string{}
	for i := range maxLabels + 1 {
		tooMany["k"+strconv.Itoa(i)] = "v"
	}

	const key = "projects/p/locations/us-central1/keyRings/r/cryptoKeys/k"

	tests := []struct {
		name string
		cfg  driver.CacheConfig
		want string
	}{
		{"upper case id", driver.CacheConfig{Name: "Bad"}, "invalid instance id"},
		{"id starting with a digit", driver.CacheConfig{Name: "1c"}, "invalid instance id"},
		{"id ending in a hyphen", driver.CacheConfig{Name: "c-"}, "invalid instance id"},
		{"id of 41 characters", driver.CacheConfig{Name: "a" + strings.Repeat("b", 40)}, "invalid instance id"},
		{"bad id in a full name", driver.CacheConfig{Name: "projects/p/locations/l/instances/a_b"}, "invalid instance id"},
		{"label key", driver.CacheConfig{Tags: map[string]string{"Env": "x"}}, "invalid label key"},
		{"label key starting with a digit", driver.CacheConfig{Tags: map[string]string{"1a": "x"}}, "invalid label key"},
		{"label value", driver.CacheConfig{Tags: map[string]string{"env": "A B"}}, "invalid value"},
		{"long label value", driver.CacheConfig{Tags: map[string]string{"env": strings.Repeat("a", 64)}}, "invalid value"},
		{"too many labels", driver.CacheConfig{Tags: tooMany}, "at most 64 labels"},
		{"zone of another region", driver.CacheConfig{Tags: tagged(driver.RedisZoneTag, "europe-west1-b")}, "not a zone of region"},
		{
			"alternative zone on BASIC",
			driver.CacheConfig{Tags: tagged(driver.RedisAlternativeZoneTag, "us-central1-b")}, "STANDARD_HA tier only",
		},
		{"same zone twice", driver.CacheConfig{NodeType: tierStandardHA, Tags: map[string]string{
			driver.RedisZoneTag: "us-central1-b", driver.RedisAlternativeZoneTag: "us-central1-b",
		}}, "must differ"},
		{"connect mode", driver.CacheConfig{Tags: region, NodeType: tierBasic,
			Redis: &driver.RedisSpec{MemorySizeGB: 1, ConnectMode: "VPN"}}, "invalid connectMode"},
		{"transit mode", driver.CacheConfig{Tags: region, NodeType: tierBasic,
			Redis: &driver.RedisSpec{MemorySizeGB: 1, TransitEncryptionMode: "TLS"}}, "invalid transitEncryptionMode"},
		{"key form", driver.CacheConfig{Tags: region, NodeType: tierBasic,
			Redis: &driver.RedisSpec{MemorySizeGB: 1, CustomerManagedKey: "my-key"}}, "invalid customerManagedKey"},
		{"key of another region", driver.CacheConfig{Tags: tagged("env", "x"), NodeType: tierBasic,
			Redis: &driver.RedisSpec{MemorySizeGB: 1, CustomerManagedKey: strings.Replace(key, "us-central1", "global", 1)}},
			"must be in the region"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.cfg.Name == "" {
				tc.cfg.Name = "c"
			}

			_, err := m.CreateCache(ctx, tc.cfg)
			assert.True(t, errors.IsInvalidArgument(err), "%v", err)
			assert.ErrorContains(t, err, tc.want)
		})
	}

	info, err := m.CreateCache(ctx, driver.CacheConfig{Name: "a" + strings.Repeat("b", 39), NodeType: tierStandardHA,
		Tags: tagged(driver.RedisAlternativeZoneTag, "us-central1-a"),
		Redis: &driver.RedisSpec{MemorySizeGB: 5, CustomerManagedKey: key,
			ConnectMode: "CONNECT_MODE_UNSPECIFIED", TransitEncryptionMode: "TRANSIT_ENCRYPTION_MODE_UNSPECIFIED"}})
	require.NoError(t, err)
	assert.Equal(t, key, info.Redis.CustomerManagedKey)
	assert.Equal(t, defaultConnectMode, info.ConnectMode)
	assert.Empty(t, info.Redis.TransitEncryptionMode)
	assert.Equal(t, "us-central1-b", info.Tags[driver.RedisZoneTag], "the primary leaves the alternative zone free")

	_, err = m.UpdateCache(ctx, driver.CacheConfig{Name: "a" + strings.Repeat("b", 39), Tags: map[string]string{"Env": "x"}})
	assert.True(t, errors.IsInvalidArgument(err), "label on update: %v", err)

	err = m.CheckInstanceMask(ctx, nil)
	assert.ErrorContains(t, err, "updateMask is required")
}
