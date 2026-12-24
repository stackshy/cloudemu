package memorystore_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/api/googleapi"
	redis "google.golang.org/api/redis/v1"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/server/gcp/memorystore"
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

// TestStandaloneOperationPoll covers a handler served on its own, which
// answers polls of its operations itself.
func TestStandaloneOperationPoll(t *testing.T) {
	ts := httptest.NewServer(memorystore.New(cloudemu.NewGCP().Memorystore))
	t.Cleanup(ts.Close)

	resp, err := http.Get(ts.URL + "/v1/" + parent() + "/operations/op-1")
	if err != nil {
		t.Fatal(err)
	}

	defer resp.Body.Close()

	var op struct {
		Name string `json:"name"`
		Done bool   `json:"done"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&op); err != nil || !op.Done || !strings.HasSuffix(op.Name, "/operations/op-1") {
		t.Errorf("poll = %+v, %v", op, err)
	}

	req, _ := http.NewRequest(http.MethodPut, ts.URL+"/v1/"+parent()+"/operations/op-1", nil)

	put, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}

	put.Body.Close()

	if put.StatusCode != http.StatusBadRequest {
		t.Errorf("PUT operation = %d, want 400", put.StatusCode)
	}
}
