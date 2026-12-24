package memorystore_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"google.golang.org/api/option"
	redis "google.golang.org/api/redis/v1"

	"github.com/stackshy/cloudemu/v2"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// legacyInstance is an instance the way builds before the backend kept the
// sizing stored it: everything in reserved tags, EngineVersion empty.
func legacyInstance(id, tier string, tags map[string]string) cachedriver.CacheInfo {
	tags["cloudemu:gcpLocation"] = testLocation

	return cachedriver.CacheInfo{
		Name: "projects/" + testProject + "/instances/" + id, NodeType: tier, Engine: "redis",
		Status: "READY", Endpoint: "10.0.0.3:6379", Scope: scope.Scope{Project: testProject}, Tags: tags,
	}
}

func TestSDKMemorystoreLegacySnapshotRestore(t *testing.T) {
	infos := map[string]cachedriver.CacheInfo{
		"v72": legacyInstance("v72", "STANDARD_HA", map[string]string{
			"cloudemu:gcpRedisVersion": "REDIS_7_2", "cloudemu:gcpMemorySizeGb": "5",
		}),
		"v40": legacyInstance("v40", "BASIC", map[string]string{"cloudemu:gcpRedisVersion": "REDIS_4_0"}),
		"cfg70": legacyInstance("cfg70", "BASIC", map[string]string{
			"cloudemu:gcpRedisVersion": "REDIS_7_0", "cloudemu:gcpAuthEnabled": "true",
			"cloudemu:gcpRedisConfigs": `{"lazyfree-lazy-eviction":"yes"}`,
		}),
		"ha2": legacyInstance("ha2", "STANDARD_HA", map[string]string{
			"cloudemu:gcpMemorySizeGb": "5", "cloudemu:gcpReplicaCount": "2",
		}),
	}

	caches := map[string]any{}
	for id, info := range infos {
		caches[id] = map[string]any{"info": info}
	}

	snap, err := json.Marshal(map[string]any{"caches": caches})
	if err != nil {
		t.Fatal(err)
	}

	cloud := cloudemu.NewGCP()
	ctx := context.Background()

	if err := cloud.Memorystore.Restore(ctx, snap); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	ts := httptest.NewServer(gcpserver.NewFromProvider(cloud))
	t.Cleanup(ts.Close)

	svc, err := redis.NewService(ctx, option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	instances := svc.Projects.Locations.Instances

	// The stored version is kept, so a lower target is not an upgrade.
	_, err = instances.Upgrade(instanceName("v72"), &redis.UpgradeInstanceRequest{RedisVersion: "REDIS_7_0"}).Context(ctx).Do()
	assertHTTPCode(t, err, http.StatusBadRequest)

	if _, err := instances.Upgrade(instanceName("v40"), &redis.UpgradeInstanceRequest{RedisVersion: "REDIS_5_0"}).
		Context(ctx).Do(); err != nil {
		t.Errorf("upgrade v40 to 5.0: %v", err)
	}

	for _, id := range []string{"v72", "cfg70", "ha2"} {
		if _, err := instances.Patch(instanceName(id), &redis.Instance{Labels: map[string]string{"env": "dev"}}).
			UpdateMask("labels").Context(ctx).Do(); err != nil {
			t.Errorf("labels patch %s: %v", id, err)
		}
	}

	want := map[string]struct {
		version  string
		memory   int64
		replicas int64
	}{
		"v72": {"REDIS_7_2", 5, 1}, "v40": {"REDIS_5_0", 1, 0}, "cfg70": {"REDIS_7_0", 1, 0}, "ha2": {"REDIS_6_X", 5, 2},
	}

	for id, w := range want {
		got, err := instances.Get(instanceName(id)).Context(ctx).Do()
		if err != nil {
			t.Fatalf("Get %s: %v", id, err)
		}

		if got.RedisVersion != w.version || got.MemorySizeGb != w.memory || got.ReplicaCount != w.replicas {
			t.Errorf("%s: version=%s memory=%d replicas=%d, want %+v", id, got.RedisVersion, got.MemorySizeGb, got.ReplicaCount, w)
		}
	}

	cfg, err := instances.Get(instanceName("cfg70")).Context(ctx).Do()
	if err != nil || cfg.RedisConfigs["lazyfree-lazy-eviction"] != "yes" || !cfg.AuthEnabled {
		t.Errorf("cfg70 = %+v, %v", cfg, err)
	}

	auth, err := instances.GetAuthString(instanceName("cfg70")).Context(ctx).Do()
	if err != nil || auth.AuthString == "" {
		t.Errorf("authString = %+v, %v", auth, err)
	}
}
