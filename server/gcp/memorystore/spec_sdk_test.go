package memorystore_test

import (
	"context"
	"net/http"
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

	if _, err := instances.Patch(instanceName("p"), &redis.Instance{
		MemorySizeGb: 8, ReadReplicasMode: "READ_REPLICAS_ENABLED", ReplicaCount: 3,
		RedisConfigs: map[string]string{"maxmemory-policy": "allkeys-lru"},
	}).UpdateMask("memorySizeGb,readReplicasMode,replicaCount,redisConfigs").Context(ctx).Do(); err != nil {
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
		got.ConnectMode != "DIRECT_PEERING" || got.ReadEndpoint == "" {
		t.Errorf("after patch: %+v", got)
	}
}
