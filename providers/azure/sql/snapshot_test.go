package sql

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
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
}

func TestRestoreLegacyDatabaseObjective(t *testing.T) {
	ctx := context.Background()
	src := newTestMock()
	mustServer(t, src, "srv1")
	src.databases.Set(dbKey("srv1", "app"), rdsdriver.Database{
		Server: "srv1", Name: "app", SKUName: "GP_Gen5", SKUCapacity: 4,
	})

	data, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	requireNoError(t, err)
	dst := newTestMock()
	requireNoError(t, dst.Restore(ctx, data))

	db, err := dst.GetDatabase(ctx, "srv1", "app")
	requireNoError(t, err)
	assertEqual(t, "GP_Gen5_4", db.ServiceObjectiveName)
	rows, err := dst.ListDatabases(ctx, "srv1")
	requireNoError(t, err)
	assertEqual(t, 1, len(rows))
	assertEqual(t, "GP_Gen5_4", rows[0].ServiceObjectiveName)
}
