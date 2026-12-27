package memorystore_test

import (
	"context"
	"net/http"
	"net/netip"
	"strings"
	"testing"

	redis "google.golang.org/api/redis/v1"
)

func TestSDKMemorystoreCreateSizingRules(t *testing.T) {
	svc := newRedisService(t)
	ctx := context.Background()
	instances := svc.Projects.Locations.Instances

	bad := map[string]*redis.Instance{
		"no-memory":       {Tier: "BASIC"},
		"too-big":         {Tier: "BASIC", MemorySizeGb: 301},
		"bad-tier":        {Tier: "BOGUS", MemorySizeGb: 1},
		"bad-version":     {Tier: "BASIC", MemorySizeGb: 1, RedisVersion: "REDIS_9_9"},
		"basic-replicas":  {Tier: "BASIC", MemorySizeGb: 1, ReplicaCount: 1},
		"basic-rr":        {Tier: "BASIC", MemorySizeGb: 5, ReadReplicasMode: "READ_REPLICAS_ENABLED"},
		"small-rr":        {Tier: "STANDARD_HA", MemorySizeGb: 4, ReadReplicasMode: "READ_REPLICAS_ENABLED"},
		"old-rr":          {Tier: "STANDARD_HA", MemorySizeGb: 5, RedisVersion: "REDIS_4_0", ReadReplicasMode: "READ_REPLICAS_ENABLED"},
		"six-replicas":    {Tier: "STANDARD_HA", MemorySizeGb: 5, ReadReplicasMode: "READ_REPLICAS_ENABLED", ReplicaCount: 6},
		"ha-two-replicas": {Tier: "STANDARD_HA", MemorySizeGb: 5, ReplicaCount: 2},
		"unknown-config":  {Tier: "BASIC", MemorySizeGb: 1, RedisConfigs: map[string]string{"save": "60 1"}},
		"config-too-new":  {Tier: "BASIC", MemorySizeGb: 1, RedisVersion: "REDIS_6_X", RedisConfigs: map[string]string{"maxmemory-clients": "10%"}},
		"bad-policy":      {Tier: "BASIC", MemorySizeGb: 1, RedisConfigs: map[string]string{"maxmemory-policy": "bogus"}},
		"bad-yes-no":      {Tier: "BASIC", MemorySizeGb: 1, RedisConfigs: map[string]string{"activedefrag": "banana"}},
		"maxmemory-big":   {Tier: "BASIC", MemorySizeGb: 7, RedisConfigs: map[string]string{"maxmemory-gb": "999"}},
		"bad-persistence": {Tier: "BASIC", MemorySizeGb: 1, PersistenceConfig: &redis.PersistenceConfig{
			PersistenceMode: "RDB", RdbSnapshotStartTime: "tomorrow",
		}},
	}

	for id, inst := range bad {
		_, err := instances.Create(parent(), inst).InstanceId(id).Context(ctx).Do()
		assertHTTPCode(t, err, http.StatusBadRequest)

		_, err = instances.Get(instanceName(id)).Context(ctx).Do()
		assertHTTPCode(t, err, http.StatusNotFound)
	}
}

func TestSDKMemorystoreReplicaDefaultsAndNodes(t *testing.T) {
	svc := newRedisService(t)
	ctx := context.Background()
	instances := svc.Projects.Locations.Instances

	cases := []struct {
		id        string
		inst      *redis.Instance
		replicas  int64
		altZone   bool
		nodeCount int
	}{
		{"basic", &redis.Instance{Tier: "BASIC", MemorySizeGb: 1}, 0, false, 1},
		{"ha", &redis.Instance{Tier: "STANDARD_HA", MemorySizeGb: 1}, 1, true, 2},
		{"rr", &redis.Instance{Tier: "STANDARD_HA", MemorySizeGb: 5, ReadReplicasMode: "READ_REPLICAS_ENABLED"}, 2, true, 3},
	}

	for _, tc := range cases {
		if _, err := instances.Create(parent(), tc.inst).InstanceId(tc.id).Context(ctx).Do(); err != nil {
			t.Fatalf("Create %s: %v", tc.id, err)
		}

		got, err := instances.Get(instanceName(tc.id)).Context(ctx).Do()
		if err != nil {
			t.Fatalf("Get %s: %v", tc.id, err)
		}

		if got.ReplicaCount != tc.replicas || len(got.Nodes) != tc.nodeCount || (got.AlternativeLocationId != "") != tc.altZone {
			t.Errorf("%s: replicaCount=%d nodes=%d alternativeLocationId=%q", tc.id, got.ReplicaCount, len(got.Nodes),
				got.AlternativeLocationId)
		}

		if got.ReadReplicasMode != "READ_REPLICAS_DISABLED" && tc.id != "rr" {
			t.Errorf("%s: readReplicasMode = %q, want READ_REPLICAS_DISABLED", tc.id, got.ReadReplicasMode)
		}
	}
}

func TestSDKMemorystorePatchRules(t *testing.T) {
	svc := newRedisService(t)
	ctx := context.Background()
	instances := svc.Projects.Locations.Instances

	if _, err := instances.Create(parent(), &redis.Instance{Tier: "STANDARD_HA", MemorySizeGb: 5}).
		InstanceId("p").Context(ctx).Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	rejected := []struct {
		mask string
		body *redis.Instance
	}{
		{"tier", &redis.Instance{Tier: "BASIC"}},
		{"connectMode", &redis.Instance{ConnectMode: "PRIVATE_SERVICE_ACCESS"}},
		{"locationId", &redis.Instance{LocationId: "us-central1-c"}},
		{"authorizedNetwork", &redis.Instance{AuthorizedNetwork: "other"}},
		{"redisVersion", &redis.Instance{RedisVersion: "REDIS_7_2"}},
		{"memorySizeGb", &redis.Instance{MemorySizeGb: 301}},
		{"redisConfigs", &redis.Instance{RedisConfigs: map[string]string{"save": "60 1"}}},
	}

	for _, tc := range rejected {
		_, err := instances.Patch(instanceName("p"), tc.body).UpdateMask(tc.mask).Context(ctx).Do()
		assertHTTPCode(t, err, http.StatusBadRequest)
	}

	// No mask: a full instance body with a different tier is still a tier change.
	_, err := instances.Patch(instanceName("p"), &redis.Instance{Tier: "BASIC", MemorySizeGb: 5}).Context(ctx).Do()
	assertHTTPCode(t, err, http.StatusBadRequest)

	// Enabling read replicas on an existing instance needs secondaryIpRange.
	_, err = instances.Patch(instanceName("p"), &redis.Instance{ReadReplicasMode: "READ_REPLICAS_ENABLED"}).
		UpdateMask("readReplicasMode").Context(ctx).Do()
	assertHTTPCode(t, err, http.StatusBadRequest)

	if _, err := instances.Patch(instanceName("p"), &redis.Instance{
		MemorySizeGb: 8, ReadReplicasMode: "READ_REPLICAS_ENABLED", ReplicaCount: 3, SecondaryIpRange: "auto",
		RedisConfigs: map[string]string{"maxmemory-policy": "allkeys-lru"},
	}).UpdateMask("memorySizeGb,readReplicasMode,replicaCount,redisConfigs,secondaryIpRange").Context(ctx).Do(); err != nil {
		t.Fatalf("Patch: %v", err)
	}

	_, err = instances.Patch(instanceName("p"), &redis.Instance{ReadReplicasMode: "READ_REPLICAS_DISABLED"}).
		UpdateMask("readReplicasMode").Context(ctx).Do()
	assertHTTPCode(t, err, http.StatusBadRequest)

	got, err := instances.Get(instanceName("p")).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.Tier != "STANDARD_HA" || got.MemorySizeGb != 8 || got.ReplicaCount != 3 ||
		got.ReadReplicasMode != "READ_REPLICAS_ENABLED" || got.RedisConfigs["maxmemory-policy"] != "allkeys-lru" ||
		got.ConnectMode != "DIRECT_PEERING" || got.ReadEndpoint == "" || !strings.HasSuffix(got.SecondaryIpRange, "/28") {
		t.Errorf("after patch: %+v", got)
	}
}

func TestSDKMemorystorePersistenceConfig(t *testing.T) {
	svc := newRedisService(t)
	ctx := context.Background()
	instances := svc.Projects.Locations.Instances

	if _, err := instances.Create(parent(), &redis.Instance{Tier: "BASIC", MemorySizeGb: 1}).
		InstanceId("pc").Context(ctx).Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	got, err := instances.Get(instanceName("pc")).Context(ctx).Do()
	if err != nil || got.PersistenceConfig == nil || got.PersistenceConfig.PersistenceMode != "DISABLED" {
		t.Fatalf("default persistence = %+v, %v", got.PersistenceConfig, err)
	}

	if _, err := instances.Patch(instanceName("pc"), &redis.Instance{PersistenceConfig: &redis.PersistenceConfig{
		PersistenceMode: "RDB", RdbSnapshotPeriod: "SIX_HOURS",
	}}).UpdateMask("persistenceConfig").Context(ctx).Do(); err != nil {
		t.Fatalf("Patch: %v", err)
	}

	got, err = instances.Get(instanceName("pc")).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if p := got.PersistenceConfig; p.PersistenceMode != "RDB" || p.RdbSnapshotPeriod != "SIX_HOURS" || p.RdbSnapshotStartTime == "" {
		t.Errorf("persistence = %+v", p)
	}

	_, err = instances.Patch(instanceName("pc"), &redis.Instance{PersistenceConfig: &redis.PersistenceConfig{
		PersistenceMode: "RDB", RdbSnapshotPeriod: "TWO_DAYS",
	}}).UpdateMask("persistenceConfig").Context(ctx).Do()
	assertHTTPCode(t, err, http.StatusBadRequest)
}

func TestSDKMemorystoreMaintenanceVersionAndNestedMask(t *testing.T) {
	svc := newRedisService(t)
	ctx := context.Background()
	instances := svc.Projects.Locations.Instances

	if _, err := instances.Create(parent(), &redis.Instance{Tier: "BASIC", MemorySizeGb: 1}).
		InstanceId("mv").Context(ctx).Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	if _, err := instances.Patch(instanceName("mv"), &redis.Instance{
		MaintenanceVersion: "20250101_00_00",
		PersistenceConfig:  &redis.PersistenceConfig{PersistenceMode: "RDB"},
	}).UpdateMask("maintenance_version,persistence_config.persistence_mode").Context(ctx).Do(); err != nil {
		t.Fatalf("Patch: %v", err)
	}

	got, err := instances.Get(instanceName("mv")).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.MaintenanceVersion != "20250101_00_00" || got.PersistenceConfig.PersistenceMode != "RDB" ||
		got.PersistenceConfig.RdbSnapshotPeriod != "TWENTY_FOUR_HOURS" {
		t.Errorf("got maintenanceVersion=%q persistence=%+v", got.MaintenanceVersion, got.PersistenceConfig)
	}
}

func TestSDKMemorystorePersistenceSubfieldMask(t *testing.T) {
	svc := newRedisService(t)
	ctx := context.Background()
	instances := svc.Projects.Locations.Instances

	if _, err := instances.Create(parent(), &redis.Instance{Tier: "BASIC", MemorySizeGb: 1,
		PersistenceConfig: &redis.PersistenceConfig{PersistenceMode: "RDB", RdbSnapshotPeriod: "ONE_HOUR"},
	}).InstanceId("ps").Context(ctx).Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	if _, err := instances.Patch(instanceName("ps"), &redis.Instance{
		PersistenceConfig: &redis.PersistenceConfig{RdbSnapshotPeriod: "TWELVE_HOURS"},
	}).UpdateMask("persistenceConfig.rdbSnapshotPeriod").Context(ctx).Do(); err != nil {
		t.Fatalf("Patch: %v", err)
	}

	got, err := instances.Get(instanceName("ps")).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if p := got.PersistenceConfig; p.PersistenceMode != "RDB" || p.RdbSnapshotPeriod != "TWELVE_HOURS" {
		t.Errorf("persistence = %+v, want RDB every twelve hours", p)
	}

	_, err = instances.Patch(instanceName("ps"), &redis.Instance{}).
		UpdateMask("persistenceConfig.bogus").Context(ctx).Do()
	assertHTTPCode(t, err, http.StatusBadRequest)
}

// TestSDKMemorystoreReservedIPRange guards that every instance reports the range
// reserved for it and has its host inside that range.
func TestSDKMemorystoreReservedIPRange(t *testing.T) {
	svc := newRedisService(t)
	ctx := context.Background()
	instances := svc.Projects.Locations.Instances

	cases := []struct {
		id, want string
		bits     int
		inst     *redis.Instance
	}{
		{"default", "", 29, &redis.Instance{Tier: "BASIC", MemorySizeGb: 1}},
		{"replicas", "", 28, &redis.Instance{Tier: "STANDARD_HA", MemorySizeGb: 5, ReadReplicasMode: "READ_REPLICAS_ENABLED"}},
		{"requested", "192.168.7.0/29", 29, &redis.Instance{Tier: "BASIC", MemorySizeGb: 1, ReservedIpRange: "192.168.7.0/29"}},
		{"large", "192.168.8.0/26", 26, &redis.Instance{Tier: "STANDARD_HA", MemorySizeGb: 5,
			ReadReplicasMode: "READ_REPLICAS_ENABLED", ReservedIpRange: "192.168.8.0/26"}},
	}

	for _, tc := range cases {
		if _, err := instances.Create(parent(), tc.inst).InstanceId(tc.id).Context(ctx).Do(); err != nil {
			t.Fatalf("Create %s: %v", tc.id, err)
		}

		got, err := instances.Get(instanceName(tc.id)).Context(ctx).Do()
		if err != nil {
			t.Fatalf("Get %s: %v", tc.id, err)
		}

		prefix, err := netip.ParsePrefix(got.ReservedIpRange)
		if err != nil {
			t.Fatalf("%s: reservedIpRange %q: %v", tc.id, got.ReservedIpRange, err)
		}

		if prefix.Bits() != tc.bits || (tc.want != "" && got.ReservedIpRange != tc.want) {
			t.Errorf("%s: reservedIpRange = %s, want %s/%d", tc.id, got.ReservedIpRange, tc.want, tc.bits)
		}

		if host, err := netip.ParseAddr(got.Host); err != nil || !prefix.Contains(host) {
			t.Errorf("%s: host %s is outside %s", tc.id, got.Host, prefix)
		}
	}

	// With private service access the range is the name of an allocated one.
	if _, err := instances.Create(parent(), &redis.Instance{Tier: "BASIC", MemorySizeGb: 1,
		ConnectMode: "PRIVATE_SERVICE_ACCESS", ReservedIpRange: "my-range"}).InstanceId("psa").Context(ctx).Do(); err != nil {
		t.Fatalf("Create psa: %v", err)
	}

	got, err := instances.Get(instanceName("psa")).Context(ctx).Do()
	if err != nil || got.ReservedIpRange != "my-range" || got.Host == "" {
		t.Errorf("psa = %+v, %v", got, err)
	}
}

func TestSDKMemorystoreCreateNeedsTier(t *testing.T) {
	svc := newRedisService(t)
	ctx := context.Background()

	_, err := svc.Projects.Locations.Instances.Create(parent(), &redis.Instance{MemorySizeGb: 1}).
		InstanceId("no-tier").Context(ctx).Do()
	assertHTTPCode(t, err, http.StatusBadRequest)

	if !strings.Contains(err.Error(), "tier is required") {
		t.Errorf("error does not name the field: %v", err)
	}
}
