package resourcediscovery

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/aws/elasticache"
	azurecache "github.com/stackshy/cloudemu/v2/providers/azure/cache"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func TestWalkCache(t *testing.T) {
	ctx := context.Background()
	opts := config.NewOptions(config.WithClock(config.NewFakeClock(time.Unix(0, 0))))
	c := elasticache.New(opts)

	if _, err := c.CreateCache(ctx, cachedriver.CacheConfig{Name: "sessions", NodeType: "cache.t3.micro", Engine: "redis"}); err != nil {
		t.Fatalf("create cache: %v", err)
	}

	eng := New(ProviderAWS, "123456789012", "us-east-1", &Drivers{Cache: c})

	res, err := eng.ListAll(ctx)
	if err != nil {
		t.Fatalf("ListAll: %v", err)
	}

	var found int
	for i := range res {
		if res[i].Service == ServiceCache && res[i].Type == TypeCacheCluster {
			found++
			if res[i].ID != "sessions" {
				t.Fatalf("cache ID = %q, want sessions", res[i].ID)
			}
		}
	}

	if found != 1 {
		t.Fatalf("expected 1 discovered cache, got %d (of %d resources)", found, len(res))
	}
}

func TestWalkCacheAzureARN(t *testing.T) {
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

	wantARN := "/subscriptions/sub-1/resourceGroups/rg1/providers/Microsoft.Cache/redis/redis12345"

	var found int
	for i := range res {
		if res[i].Service == ServiceCache && res[i].Type == TypeCacheCluster {
			found++
			if res[i].ARN != wantARN {
				t.Fatalf("cache ARN = %q, want %q", res[i].ARN, wantARN)
			}
		}
	}

	if found != 1 {
		t.Fatalf("expected 1 discovered cache, got %d", found)
	}
}
