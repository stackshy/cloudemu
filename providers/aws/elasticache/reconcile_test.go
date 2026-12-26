package elasticache

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	"github.com/stackshy/cloudemu/v2/services/cache/driver"
)

// TestReconcileProvisionsEngineBackedResources: a restored
// Redis cluster and every replication group get a server, a Memcached cluster does
// not.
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

	if _, err := from.CreateReplicationGroup(ctx, driver.ReplicationGroupConfig{
		ID: "rg", Description: "d", Engine: "redis",
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := from.CreateReplicationGroup(ctx, driver.ReplicationGroupConfig{
		ID: "sharded", Description: "d", Engine: "redis", NumNodeGroups: 2, AutomaticFailoverEnabled: true,
	}); err != nil {
		t.Fatal(err)
	}

	enginetest.CheckReconcile(t, from, to, again,
		config.CacheProvisionRequest{CacheID: "r1", Engine: "redis"},
		config.CacheProvisionRequest{CacheID: "rg", Engine: "redis"},
		config.CacheProvisionRequest{CacheID: "sharded", Engine: "redis"})

	r1, _ := to.caches.Get("r1")
	rg, _ := to.replicationGroups.Get("rg")
	sharded, _ := to.replicationGroups.Get("sharded")

	if r1.info.Endpoint != again.Host+":6379" || rg.PrimaryAddress != again.Host || sharded.ConfigurationAddress != again.Host {
		t.Errorf("addresses = %q, %q, %q, want %s", r1.info.Endpoint, rg.PrimaryAddress, sharded.ConfigurationAddress, again.Host)
	}
}
