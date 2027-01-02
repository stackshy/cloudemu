package sql

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

func TestSnapshotRoundTripSQL(t *testing.T) {
	ctx := context.Background()
	src := newTestMock()

	if _, err := src.CreateCluster(ctx, validServerConfig("srv1")); err != nil {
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

func TestSnapshotRoundTripAzureADAdministrator(t *testing.T) {
	ctx := context.Background()
	src := newTestMock()

	_, err := src.CreateCluster(ctx, rdsdriver.ClusterConfig{
		ID:                        "entra-only",
		Location:                  "eastus",
		AzureADOnlyAuthentication: true,
		AzureADAdministrator: &rdsdriver.AzureADAdministrator{
			AdministratorType: "ActiveDirectory",
			PrincipalType:     "Group",
			Login:             "db-admins",
			SID:               "00000000-0000-0000-0000-000000000001",
			TenantID:          "00000000-0000-0000-0000-0000000000ff",
		},
	})
	requireNoError(t, err)

	data, err := snapshottest.Take(ctx, src, snapshot.Options{})
	requireNoError(t, err)

	dst := newTestMock()
	requireNoError(t, dst.Restore(ctx, data))

	clusters, err := dst.DescribeClusters(ctx, []string{"entra-only"})
	requireNoError(t, err)
	if len(clusters) != 1 {
		t.Fatalf("got %d clusters after restore, want 1", len(clusters))
	}

	got := clusters[0]
	if got.AzureADAdministrator == nil {
		t.Fatal("AzureADAdministrator = nil after restore")
	}
	assertEqual(t, "Group", got.AzureADAdministrator.PrincipalType)
	assertEqual(t, "db-admins", got.AzureADAdministrator.Login)
	assertEqual(t, "00000000-0000-0000-0000-000000000001", got.AzureADAdministrator.SID)
	assertEqual(t, "00000000-0000-0000-0000-0000000000ff", got.AzureADAdministrator.TenantID)
	if got.MasterUsername == "" {
		t.Fatal("MasterUsername is empty after restore")
	}

	admin, err := dst.GetAADAdmin(ctx, "entra-only", "ActiveDirectory")
	requireNoError(t, err)
	assertEqual(t, "db-admins", admin.Login)
}

func TestRestoreBackfillsLegacyAzureADAdministrator(t *testing.T) {
	ctx := context.Background()
	src := newTestMock()

	_, err := src.CreateCluster(ctx, rdsdriver.ClusterConfig{
		ID:                        "entra-only",
		Location:                  "eastus",
		AzureADOnlyAuthentication: true,
		AzureADAdministrator: &rdsdriver.AzureADAdministrator{
			AdministratorType: "ActiveDirectory",
			PrincipalType:     "Group",
			Login:             "db-admins",
			SID:               "00000000-0000-0000-0000-000000000001",
			TenantID:          "00000000-0000-0000-0000-0000000000ff",
		},
	})
	requireNoError(t, err)

	data, err := snapshottest.Take(ctx, src, snapshot.Options{})
	requireNoError(t, err)

	var legacy sqlSnapshot
	requireNoError(t, json.Unmarshal(data.State, &legacy))

	var clusters map[string]rdsdriver.Cluster
	requireNoError(t, json.Unmarshal(legacy.Clusters, &clusters))

	for id, cluster := range clusters {
		cluster.AzureADAdministrator = nil
		clusters[id] = cluster
	}

	legacy.Clusters, err = json.Marshal(clusters)
	requireNoError(t, err)

	legacyState, err := json.Marshal(legacy)
	requireNoError(t, err)

	dst := newTestMock()
	requireNoError(t, dst.Restore(ctx, snapshot.Segment{State: legacyState}))

	got, err := dst.DescribeClusters(ctx, []string{"entra-only"})
	requireNoError(t, err)
	if len(got) != 1 || got[0].AzureADAdministrator == nil {
		t.Fatalf("restored clusters = %+v, want backfilled administrator", got)
	}

	admin := got[0].AzureADAdministrator
	assertEqual(t, "ActiveDirectory", admin.AdministratorType)
	assertEqual(t, "", admin.PrincipalType)
	assertEqual(t, "db-admins", admin.Login)
	assertEqual(t, "00000000-0000-0000-0000-000000000001", admin.SID)
	assertEqual(t, "00000000-0000-0000-0000-0000000000ff", admin.TenantID)
}
