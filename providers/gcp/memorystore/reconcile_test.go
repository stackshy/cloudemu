package memorystore

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	"github.com/stackshy/cloudemu/v2/services/cache/driver"
)

// TestReconcileProvisionsEngineBackedResources: a restored
// Redis instance gets a server, a Memcached one does not.
func TestReconcileProvisionsEngineBackedResources(t *testing.T) {
	ctx := t.Context()

	made, again := &enginetest.Recorder{}, &enginetest.Recorder{Host: "127.0.0.2"}
	from, to := New(config.NewOptions(made.Options()...)), New(config.NewOptions(again.Options()...))

	if _, err := from.CreateCache(ctx, driver.CacheConfig{Name: "r1", Engine: "redis"}); err != nil {
		t.Fatal(err)
	}

	if _, err := from.CreateCache(ctx, driver.CacheConfig{Name: "m1", Engine: "memcached"}); err != nil {
		t.Fatal(err)
	}

	r1, err := from.storedInfo("r1")
	if err != nil {
		t.Fatal(err)
	}

	enginetest.CheckReconcile(t, from, to, again, config.CacheProvisionRequest{CacheID: r1.Name, Engine: "redis"})

	got, err := to.storedInfo("r1")
	if want := again.Host + ":6379"; err != nil || got.Endpoint != want {
		t.Errorf("endpoint = %q, %v, want %q", got.Endpoint, err, want)
	}
}
