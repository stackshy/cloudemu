package memorystore

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/cache/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func checkStart(t *testing.T, start *opdriver.Start, ok bool, parent, verb string) {
	t.Helper()

	if !ok || start.Service != driver.RedisOperationService || start.Parent != parent || start.Type != verb ||
		start.Target != parent+"/instances/cache" || !strings.HasPrefix(start.Name, parent+"/operations/") {
		t.Errorf("start = %+v, %v; want verb %s in %s", start, ok, verb, parent)
	}
}

func TestInstanceOperations(t *testing.T) {
	m, _ := newTestMock()
	ctx := t.Context()

	const parent = "projects/test-project/locations/europe-west4"

	info, err := m.CreateCache(ctx, driver.CacheConfig{
		Name: "cache", Engine: "redis", Tags: map[string]string{driver.RedisLocationTag: "europe-west4"},
	})
	if err != nil {
		t.Fatal(err)
	}

	info.PrimaryKey = "auth-string"

	for verb, describe := range map[string]func() (opdriver.Start, bool){
		"create":   func() (opdriver.Start, bool) { return m.createCacheOperation(ctx, driver.CacheConfig{}, info) },
		"update":   func() (opdriver.Start, bool) { return m.updateCacheOperation(ctx, driver.CacheConfig{}, info) },
		"upgrade":  func() (opdriver.Start, bool) { return m.upgradeRedisVersionOperation(ctx, "cache", "REDIS_7_2", info) },
		"failover": func() (opdriver.Start, bool) { return m.failoverCacheOperation(ctx, "cache", "", info) },
		"export":   func() (opdriver.Start, bool) { return m.exportCacheOperation(ctx, "cache", "gs://b/k", info) },
		"import":   func() (opdriver.Start, bool) { return m.importCacheOperation(ctx, "cache", "gs://b/k", info) },
	} {
		start, ok := describe()
		checkStart(t, &start, ok, parent, verb)

		var got driver.CacheInfo
		if err := json.Unmarshal(start.Result, &got); err != nil || got.Name != info.Name || got.PrimaryKey != "" {
			t.Errorf("%s: result = %s, %v; want the instance without its AUTH string", verb, start.Result, err)
		}
	}

	if info.PrimaryKey == "" {
		t.Error("describing the operation cleared the caller's AUTH string")
	}
}

// TestDeleteOperationLocation: the operation of a delete is where the request
// was addressed, or in the default region for a library call.
func TestDeleteOperationLocation(t *testing.T) {
	m, _ := newTestMock()

	start, ok := m.deleteCacheOperation(t.Context(), "cache")
	checkStart(t, &start, ok, "projects/test-project/locations/us-central1", "delete")

	ctx := scope.WithRegion(scope.WithProject(t.Context(), "other"), "europe-west4")
	start, ok = m.deleteCacheOperation(ctx, "cache")
	checkStart(t, &start, ok, "projects/other/locations/europe-west4", "delete")
}
