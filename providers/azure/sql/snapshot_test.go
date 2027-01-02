package sql

import (
	"context"
	"reflect"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func TestSnapshotRoundTripSQL(t *testing.T) {
	ctx := context.Background()
	src := newTestMock()

	if _, err := src.CreateCluster(ctx, rdsdriver.ClusterConfig{ID: "srv1"}); err != nil {
		t.Fatalf("create cluster: %v", err)
	}

	if _, err := src.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "db1", ClusterID: "srv1"}); err != nil {
		t.Fatalf("create instance: %v", err)
	}

	if _, err := src.CreateFirewallRule(ctx, rdsdriver.FirewallRuleConfig{
		Server: "srv1", Name: "rule1", StartIPAddress: "10.0.0.1", EndIPAddress: "10.0.0.9",
	}); err != nil {
		t.Fatalf("create firewall rule: %v", err)
	}

	// A database auto-materializes a TDE record; both must survive the round-trip.
	if _, err := src.CreateDatabase(ctx, rdsdriver.DatabaseConfig{Server: "srv1", Name: "appdb"}); err != nil {
		t.Fatalf("create database: %v", err)
	}

	// Give the server-managed master record non-default tags so the round-trip
	// proves the stored record is preserved, not merely re-synthesized.
	src.databases.Update(dbKey("srv1", masterDatabaseName), func(db rdsdriver.Database) rdsdriver.Database {
		db.Tags = map[string]string{"snapshot-test": "preserved"}
		return db
	})
	masterBefore, err := src.GetDatabase(ctx, "srv1", masterDatabaseName)
	requireNoError(t, err)

	data, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	requireNoError(t, err)

	dst := newTestMock()
	requireNoError(t, dst.Restore(ctx, data))

	clusters, err := dst.DescribeClusters(ctx, nil)
	requireNoError(t, err)
	assertEqual(t, 1, len(clusters))
	assertEqual(t, "srv1", clusters[0].ID)

	instances, err := dst.DescribeInstances(ctx, nil)
	requireNoError(t, err)
	assertEqual(t, 1, len(instances))

	rules, err := dst.ListFirewallRules(ctx, "srv1")
	requireNoError(t, err)
	assertEqual(t, 1, len(rules))

	tde, err := dst.GetTransparentDataEncryption(ctx, "srv1", "appdb")
	requireNoError(t, err)
	assertEqual(t, rdsdriver.TDEStateEnabled, tde.State)

	master, err := dst.GetDatabase(ctx, "srv1", masterDatabaseName)
	requireNoError(t, err)
	if !reflect.DeepEqual(*masterBefore, *master) {
		t.Errorf("restored master differs from snapshot:\nbefore: %+v\n after: %+v", *masterBefore, *master)
	}
}

func TestSnapshotRestoreMaterializesMissingMasterDatabase(t *testing.T) {
	ctx := context.Background()
	src := newTestMock()

	if _, err := src.CreateCluster(ctx, rdsdriver.ClusterConfig{
		ID:       "srv1",
		Location: "westus2",
		Scope:    scope.Scope{Subscription: "sub-1", ResourceGroup: "rg-1"},
	}); err != nil {
		t.Fatalf("create cluster: %v", err)
	}

	if !src.databases.Delete(dbKey("srv1", masterDatabaseName)) {
		t.Fatal("expected created server to have a removable master record")
	}

	if _, err := src.GetDatabase(ctx, "srv1", masterDatabaseName); err == nil {
		t.Fatal("master unexpectedly present before snapshot")
	}

	data, err := snapshottest.Take(ctx, src, snapshot.Options{})
	requireNoError(t, err)

	dst := newTestMock()
	requireNoError(t, dst.Restore(ctx, data))

	master, err := dst.GetDatabase(ctx, "srv1", masterDatabaseName)
	requireNoError(t, err)
	assertEqual(t, "srv1", master.Server)
	assertEqual(t, masterDatabaseName, master.Name)
	assertEqual(t, masterDatabaseKind, master.Kind)
	assertEqual(t, masterDatabaseSKUName, master.SKUName)
	assertEqual(t, masterDatabaseSKUTier, master.SKUTier)
	assertEqual(t, "westus2", master.Location)
	assertEqual(t, masterDatabaseMaxSizeBytes, master.MaxSizeBytes)
	assertEqual(t, masterDatabaseBackupRedundancy, master.BackupStorageRedundancy)
	assertEqual(t, defaultReadScale, master.ReadScale)
	assertEqual(t,
		"/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Sql/servers/srv1/databases/master",
		master.ARN)

	list, err := dst.ListDatabases(ctx, "srv1")
	requireNoError(t, err)
	assertEqual(t, 1, len(list))
	assertEqual(t, masterDatabaseName, list[0].Name)
}
