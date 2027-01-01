package elasticache

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cache/driver"
)

// TestCreateReplicationGroupPathologicalNodeCount proves a huge NumCacheNodes
// is rejected before any member list is built.
func TestCreateReplicationGroupPathologicalNodeCount(t *testing.T) {
	m := New(config.NewOptions())

	_, err := m.CreateReplicationGroup(context.Background(), driver.ReplicationGroupConfig{
		ID: "rg-huge", Engine: "redis", NumCacheNodes: 1000500,
	})
	if !cerrors.IsInvalidArgument(err) {
		t.Fatalf("CreateReplicationGroup err = %v, want InvalidArgument", err)
	}
}
