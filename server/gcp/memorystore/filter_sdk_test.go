package memorystore_test

import (
	"context"
	"net/http"
	"testing"

	"google.golang.org/api/googleapi"
	redis "google.golang.org/api/redis/v1"
)

func TestSDKMemorystoreListFilter(t *testing.T) {
	svc := newRedisService(t)
	ctx := context.Background()
	instances := svc.Projects.Locations.Instances

	for id, inst := range map[string]*redis.Instance{
		"f-basic": {Tier: "BASIC", MemorySizeGb: 1, DisplayName: "one", Labels: map[string]string{"env": "prod"},
			RedisConfigs: map[string]string{"maxmemory-policy": "allkeys-lru"}},
		"f-ha": {Tier: "STANDARD_HA", MemorySizeGb: 1, DisplayName: "two", Labels: map[string]string{"env": "dev"}},
	} {
		if _, err := instances.Create(parent(), inst).InstanceId(id).Context(ctx).Do(); err != nil {
			t.Fatalf("Create %s: %v", id, err)
		}
	}

	tests := map[string]int{
		"labels.env=prod":      1,
		`tier = "STANDARD_HA"`: 1,
		"displayName=two":      1,
		"state=READY":          2,
		"redisConfigs.maxmemory-policy=allkeys-lru": 1,
		"name=" + instanceName("f-ha"):              1,
		"memorySizeGb=1":                            2, // not modeled: matches everything
		"no equals sign":                            2,
		"=x":                                        2,
	}

	for filter, want := range tests {
		got, err := instances.List(parent()).Context(ctx).Do(googleapi.QueryParameter("filter", filter))
		if err != nil {
			t.Fatalf("List %q: %v", filter, err)
		}

		if len(got.Instances) != want {
			t.Errorf("filter %q: %d instances, want %d", filter, len(got.Instances), want)
		}
	}

	_, err := instances.List(parent()).PageToken("not-a-token").Context(ctx).Do()
	assertHTTPCode(t, err, http.StatusBadRequest)
}

// TestUnknownOperationIs404: a name no call was given is not reported as a
// finished operation.
func TestUnknownOperationIs404(t *testing.T) {
	_, err := newRedisService(t).Projects.Locations.Operations.Get(parent() + "/operations/op-1").Context(t.Context()).Do()
	assertHTTPCode(t, err, http.StatusNotFound)
}
