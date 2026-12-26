package cache

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	"github.com/stackshy/cloudemu/v2/services/cache/driver"
)

// TestReconcileProvisionsEngineBackedResources: a restored
// cache gets a server.
func TestReconcileProvisionsEngineBackedResources(t *testing.T) {
	ctx := t.Context()

	made, again := &enginetest.Recorder{}, &enginetest.Recorder{Host: "127.0.0.2"}
	from, to := New(config.NewOptions(made.Options()...)), New(config.NewOptions(again.Options()...))

	if _, err := from.CreateCache(ctx, driver.CacheConfig{Name: "r1", Engine: "redis"}); err != nil {
		t.Fatal(err)
	}

	enginetest.CheckReconcile(t, from, to, again, config.CacheProvisionRequest{CacheID: "r1", Engine: "redis"})

	got, err := to.GetCache(ctx, "r1")
	if want := again.Host + ":6379"; err != nil || got.Endpoint != want {
		t.Errorf("endpoint = %+v, %v, want %q", got, err, want)
	}
}
