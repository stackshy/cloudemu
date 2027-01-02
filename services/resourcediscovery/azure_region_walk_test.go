package resourcediscovery

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	azurecache "github.com/stackshy/cloudemu/v2/providers/azure/cache"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func TestWalkCacheAzureRegionIsResourceLocation(t *testing.T) {
	ctx := context.Background()
	opts := config.NewOptions(
		config.WithClock(config.NewFakeClock(time.Unix(0, 0))),
		config.WithAccountID("sub-1"),
	)
	c := azurecache.New(opts)

	if _, err := c.CreateCache(ctx, cachedriver.CacheConfig{
		Name:     "redis12345",
		Location: "uksouth",
		Scope:    scope.Scope{Subscription: "sub-1", ResourceGroup: "rg1"},
	}); err != nil {
		t.Fatalf("create cache: %v", err)
	}

	eng := New(ProviderAzure, "sub-1", "eastus", &Drivers{Cache: c})

	res, err := eng.ListAll(ctx)
	if err != nil {
		t.Fatalf("ListAll: %v", err)
	}

	var found int
	for i := range res {
		if res[i].Service == ServiceCache && res[i].Type == TypeCacheCluster {
			found++
			if res[i].Region != "uksouth" {
				t.Fatalf("cache Region = %q, want %q (the resource's own location, not the engine region)", res[i].Region, "uksouth")
			}
		}
	}

	if found != 1 {
		t.Fatalf("expected 1 discovered cache, got %d", found)
	}
}
