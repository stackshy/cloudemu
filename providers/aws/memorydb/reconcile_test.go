package memorydb

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	mdbdriver "github.com/stackshy/cloudemu/v2/services/memorydb/driver"
)

// TestReconcileProvisionsEngineBackedResources: a restored
// cluster gets a server, and its nodes point at it.
func TestReconcileProvisionsEngineBackedResources(t *testing.T) {
	ctx := t.Context()

	made, again := &enginetest.Recorder{}, &enginetest.Recorder{Host: "127.0.0.2"}
	from, to := New(config.NewOptions(made.Options()...)), New(config.NewOptions(again.Options()...))

	if _, err := from.CreateCluster(ctx, mdbdriver.CreateClusterConfig{Name: "c1"}); err != nil {
		t.Fatal(err)
	}

	enginetest.CheckReconcile(t, from, to, again, config.CacheProvisionRequest{CacheID: "c1", Engine: engineRedisFamily})

	c, _ := to.clusters.Get("c1")
	if c.ClusterEndpoint.Address != again.Host || c.Shards[0].Nodes[0].Endpoint.Address != again.Host {
		t.Errorf("endpoints = %+v, %+v, want %s", c.ClusterEndpoint, c.Shards[0].Nodes[0].Endpoint, again.Host)
	}
}
