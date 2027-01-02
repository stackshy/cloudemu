package sql

import (
	"context"
	"testing"

	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func TestDatabaseResourceIDsUseServerScope(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, err := m.CreateCluster(ctx, rdsdriver.ClusterConfig{
		ID:    "srv1",
		Scope: scope.Scope{Subscription: "sub-1", ResourceGroup: "rg-1"},
	})
	requireNoError(t, err)

	want := func(database string) string {
		return "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Sql/servers/srv1/databases/" + database
	}

	master, err := m.GetDatabase(ctx, "srv1", masterDatabaseName)
	requireNoError(t, err)
	assertEqual(t, want(masterDatabaseName), master.ARN)

	db, err := m.CreateDatabase(ctx, rdsdriver.DatabaseConfig{Server: "srv1", Name: "appdb"})
	requireNoError(t, err)
	assertEqual(t, want("appdb"), db.ARN)

	inst, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "portable", ClusterID: "srv1"})
	requireNoError(t, err)
	assertEqual(t, want("portable"), inst.ARN)

	_, err = m.CreateSnapshot(ctx, rdsdriver.SnapshotConfig{ID: "backup1", InstanceID: "srv1/portable"})
	requireNoError(t, err)

	restored, err := m.RestoreInstanceFromSnapshot(ctx, rdsdriver.RestoreInstanceInput{
		NewInstanceID: "srv1/restored",
		SnapshotID:    "backup1",
	})
	requireNoError(t, err)
	assertEqual(t, want("restored"), restored.ARN)
}
