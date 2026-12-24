package postgresflex

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

func TestReadReplicaRole(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	main, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID: "main", EngineVersion: "15", InstanceClass: "Standard_E4ds_v5", SKUTier: "MemoryOptimized",
		AllocatedStorage: 512, MasterUsername: "adm", Location: "eastus",
	})
	requireNoError(t, err)
	assertEqual(t, "Primary", main.ReplicationRole)
	assertEqual(t, "Enabled", main.PublicNetworkAccess)

	near, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "near", Location: "eastus", ReadReplicaSource: "main"})
	requireNoError(t, err)
	assertEqual(t, "AsyncReplica", near.ReplicationRole)
	assertEqual(t, "15 Standard_E4ds_v5 MemoryOptimized adm", near.EngineVersion+" "+near.InstanceClass+" "+near.SKUTier+" "+near.MasterUsername)
	assertEqual(t, 512, near.AllocatedStorage)

	far, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "far", Location: "westus", ReadReplicaSource: "main"})
	requireNoError(t, err)
	assertEqual(t, "GeoAsyncReplica", far.ReplicationRole)

	requireNoError(t, m.PromoteReplica(ctx, "near"))

	got, err := m.DescribeInstances(ctx, []string{"near"})
	requireNoError(t, err)
	assertEqual(t, "Primary", got[0].ReplicationRole)
	assertEqual(t, "", got[0].ReadReplicaSource)

	if err := m.PromoteReplica(ctx, "main"); !cerrors.IsInvalidArgument(err) {
		t.Errorf("promote a primary: %v", err)
	}

	if err := m.PromoteReplica(ctx, "none"); !cerrors.IsNotFound(err) {
		t.Errorf("promote a missing server: %v", err)
	}
}
