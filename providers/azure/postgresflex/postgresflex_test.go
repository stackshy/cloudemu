package postgresflex

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

func newTestMock() *Mock {
	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(
		config.WithClock(fc),
		config.WithRegion("eastus"),
	)

	return New(opts)
}

func TestCreateInstance(t *testing.T) {
	tests := []struct {
		name      string
		cfg       rdsdriver.InstanceConfig
		expectErr bool
	}{
		{
			name: "default Postgres",
			cfg: rdsdriver.InstanceConfig{
				ID: "srv1", MasterUsername: "pgadm",
			},
		},
		{
			name: "explicit SKU and storage",
			cfg: rdsdriver.InstanceConfig{
				ID:               "srv2",
				Engine:           "Postgres",
				MasterUsername:   "pgadm",
				EngineVersion:    "15",
				InstanceClass:    "Standard_D2s_v3",
				AllocatedStorage: 128,
			},
		},
		{
			name:      "missing name",
			cfg:       rdsdriver.InstanceConfig{},
			expectErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestMock()

			inst, err := m.CreateInstance(context.Background(), tc.cfg)
			assertError(t, err, tc.expectErr)

			if tc.expectErr {
				return
			}

			assertEqual(t, tc.cfg.ID, inst.ID)
			assertEqual(t, "available", inst.State)
			assertEqual(t, 5432, inst.Port)
			assertEqual(t, "Postgres", inst.Engine)
			assertNotEmpty(t, inst.ARN)

			if !strings.HasSuffix(inst.Endpoint, ".postgres.database.azure.com") {
				t.Errorf("expected endpoint to end with .postgres.database.azure.com, got %q", inst.Endpoint)
			}
		})
	}
}

func TestDuplicateCreate(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "dup", MasterUsername: "pgadm"})
	requireNoError(t, err)

	if _, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "dup", MasterUsername: "pgadm"}); err == nil {
		t.Fatal("expected AlreadyExists on duplicate create")
	}
}

func TestInstanceLifecycle(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "srv", MasterUsername: "pgadm"})
	requireNoError(t, err)

	requireNoError(t, m.StopInstance(ctx, "srv"))
	insts, err := m.DescribeInstances(ctx, []string{"srv"})
	requireNoError(t, err)
	assertEqual(t, "stopped", insts[0].State)

	// Idempotent stop.
	requireNoError(t, m.StopInstance(ctx, "srv"))

	// Cannot reboot when stopped.
	if err := m.RebootInstance(ctx, "srv"); err == nil {
		t.Fatal("expected restart on stopped server to fail")
	}

	requireNoError(t, m.StartInstance(ctx, "srv"))
	requireNoError(t, m.RebootInstance(ctx, "srv"))

	requireNoError(t, m.DeleteInstance(ctx, "srv"))

	if _, err := m.DescribeInstances(ctx, []string{"srv"}); err == nil {
		t.Fatal("expected NotFound after delete")
	}
}

func TestModifyInstance(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "srv", MasterUsername: "pgadm"})
	requireNoError(t, err)

	updated, err := m.ModifyInstance(ctx, "srv", rdsdriver.ModifyInstanceInput{
		InstanceClass:    "Standard_D4s_v3",
		AllocatedStorage: 256,
		EngineVersion:    "15",
		Tags:             map[string]string{"env": "prod"},
	})
	requireNoError(t, err)

	assertEqual(t, "Standard_D4s_v3", updated.InstanceClass)
	assertEqual(t, 256, updated.AllocatedStorage)
	assertEqual(t, "15", updated.EngineVersion)
	assertEqual(t, "prod", updated.Tags["env"])
}

func TestDescribeAll(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "a", MasterUsername: "pgadm"})
	requireNoError(t, err)

	_, err = m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "b", MasterUsername: "pgadm"})
	requireNoError(t, err)

	all, err := m.DescribeInstances(ctx, nil)
	requireNoError(t, err)
	assertEqual(t, 2, len(all))
}

func TestSnapshotAndRestore(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID:               "src",
		MasterUsername:   "pgadm",
		EngineVersion:    "15",
		AllocatedStorage: 100,
	})
	requireNoError(t, err)

	snap, err := m.CreateSnapshot(ctx, rdsdriver.SnapshotConfig{ID: "snap1", InstanceID: "src"})
	requireNoError(t, err)

	assertEqual(t, "available", snap.State)
	assertEqual(t, 100, snap.AllocatedStorage)
	assertEqual(t, "Postgres", snap.Engine)

	snaps, err := m.DescribeSnapshots(ctx, nil, "src")
	requireNoError(t, err)
	assertEqual(t, 1, len(snaps))

	restored, err := m.RestoreInstanceFromSnapshot(ctx, rdsdriver.RestoreInstanceInput{
		NewInstanceID: "restored",
		SnapshotID:    "snap1",
	})
	requireNoError(t, err)
	assertEqual(t, "restored", restored.ID)
	assertEqual(t, 100, restored.AllocatedStorage)
	assertEqual(t, 5432, restored.Port)

	// Snapshot of unknown server fails.
	if _, err := m.CreateSnapshot(ctx, rdsdriver.SnapshotConfig{ID: "x", InstanceID: "missing"}); err == nil {
		t.Fatal("expected snapshot of missing server to fail")
	}

	requireNoError(t, m.DeleteSnapshot(ctx, "snap1"))
}

func TestClusterOpsUnsupported(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	if _, err := m.CreateCluster(ctx, rdsdriver.ClusterConfig{ID: "c", Engine: "x"}); err == nil {
		t.Fatal("CreateCluster should be unsupported on Postgres Flex")
	}

	clusters, err := m.DescribeClusters(ctx, nil)
	requireNoError(t, err)
	assertEqual(t, 0, len(clusters))

	if _, err := m.ModifyCluster(ctx, "c", rdsdriver.ModifyInstanceInput{}); err == nil {
		t.Fatal("ModifyCluster should be unsupported on Postgres Flex")
	}

	if err := m.DeleteCluster(ctx, "c"); err == nil {
		t.Fatal("DeleteCluster should be unsupported on Postgres Flex")
	}

	if err := m.StartCluster(ctx, "c"); err == nil {
		t.Fatal("StartCluster should be unsupported on Postgres Flex")
	}

	if err := m.StopCluster(ctx, "c"); err == nil {
		t.Fatal("StopCluster should be unsupported on Postgres Flex")
	}

	if _, err := m.CreateClusterSnapshot(ctx, rdsdriver.ClusterSnapshotConfig{ID: "s", ClusterID: "c"}); err == nil {
		t.Fatal("CreateClusterSnapshot should be unsupported on Postgres Flex")
	}

	csnaps, err := m.DescribeClusterSnapshots(ctx, nil, "")
	requireNoError(t, err)
	assertEqual(t, 0, len(csnaps))

	if err := m.DeleteClusterSnapshot(ctx, "s"); err == nil {
		t.Fatal("DeleteClusterSnapshot should be unsupported on Postgres Flex")
	}

	if _, err := m.RestoreClusterFromSnapshot(ctx, rdsdriver.RestoreClusterInput{}); err == nil {
		t.Fatal("RestoreClusterFromSnapshot should be unsupported on Postgres Flex")
	}
}

// Hand-rolled helpers per CLAUDE.md (provider tests don't use testify).

func requireNoError(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func assertError(t *testing.T, err error, expectErr bool) {
	t.Helper()

	switch {
	case expectErr && err == nil:
		t.Fatal("expected error, got nil")
	case !expectErr && err != nil:
		t.Fatalf("unexpected error: %v", err)
	}
}

func assertEqual(t *testing.T, expected, actual any) {
	t.Helper()

	if expected != actual {
		t.Errorf("expected %v, got %v", expected, actual)
	}
}

func assertNotEmpty(t *testing.T, s string) {
	t.Helper()

	if s == "" {
		t.Error("expected non-empty string")
	}
}

func TestSubResourcesRequireServer(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	if _, err := m.CreateDatabase(ctx, rdsdriver.DatabaseConfig{Server: "ghost", Name: "db"}); err == nil {
		t.Error("CreateDatabase on missing server: expected error")
	}

	if _, err := m.CreateFirewallRule(ctx, rdsdriver.FirewallRuleConfig{Server: "ghost", Name: "r"}); err == nil {
		t.Error("CreateFirewallRule on missing server: expected error")
	}

	if _, err := m.SetConfiguration(ctx, rdsdriver.ConfigurationConfig{Server: "ghost", Name: "max_connections", Value: "100"}); err == nil {
		t.Error("SetConfiguration on missing server: expected error")
	}
}

func TestDatabaseDefaultsAndCascade(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	if _, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "srv", MasterUsername: "pgadm"}); err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}

	db, err := m.CreateDatabase(ctx, rdsdriver.DatabaseConfig{Server: "srv", Name: "app"})
	if err != nil {
		t.Fatalf("CreateDatabase: %v", err)
	}

	if db.Charset != "UTF8" || db.Collation != "en_US.utf8" {
		t.Errorf("defaults: got charset=%q collation=%q", db.Charset, db.Collation)
	}

	if _, err := m.CreateDatabase(ctx, rdsdriver.DatabaseConfig{Server: "srv", Name: "app"}); err == nil {
		t.Error("duplicate database: expected AlreadyExists")
	}

	if _, err := m.CreateFirewallRule(ctx, rdsdriver.FirewallRuleConfig{Server: "srv", Name: "r", StartIPAddress: "10.0.0.1", EndIPAddress: "10.0.0.9"}); err != nil {
		t.Fatalf("CreateFirewallRule: %v", err)
	}

	if _, err := m.SetConfiguration(ctx, rdsdriver.ConfigurationConfig{Server: "srv", Name: "max_connections", Value: "100"}); err != nil {
		t.Fatalf("SetConfiguration: %v", err)
	}

	if err := m.DeleteInstance(ctx, "srv"); err != nil {
		t.Fatalf("DeleteInstance: %v", err)
	}

	if _, err := m.ListDatabases(ctx, "srv"); err == nil {
		t.Error("ListDatabases after server delete: expected server NotFound")
	}
}

func TestCreateInstanceSeedsDefaultDatabases(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	if _, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "srv"}); err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}

	// Real Azure gives every new server the postgres and azure_maintenance
	// databases; a client that looks for the default postgres database must
	// not get a 404.
	for _, name := range []string{defaultPostgresDatabase, defaultMaintenanceDatabase} {
		db, err := m.GetDatabase(ctx, "srv", name)
		if err != nil {
			t.Fatalf("GetDatabase(%q): %v", name, err)
		}
		if db.Charset != "UTF8" || db.Collation != "en_US.utf8" {
			t.Errorf("%q defaults: got charset=%q collation=%q", name, db.Charset, db.Collation)
		}
		if !strings.HasSuffix(db.ARN, "/databases/"+name) {
			t.Errorf("%q ARN = %q, want the databases child path", name, db.ARN)
		}
	}

	dbs, err := m.ListDatabases(ctx, "srv")
	if err != nil {
		t.Fatalf("ListDatabases: %v", err)
	}
	if len(dbs) != 2 {
		t.Fatalf("got %d databases on a new server, want 2", len(dbs))
	}

	// The defaults behave like any other database: a create that reuses a
	// default name collides.
	if _, err := m.CreateDatabase(ctx, rdsdriver.DatabaseConfig{Server: "srv", Name: defaultPostgresDatabase}); err == nil {
		t.Error("CreateDatabase(postgres): expected AlreadyExists")
	}

	// Deleting the server cascades over the defaults: recreating the same ID
	// starts from the two defaults again, without leftovers.
	if _, err := m.CreateDatabase(ctx, rdsdriver.DatabaseConfig{Server: "srv", Name: "app"}); err != nil {
		t.Fatalf("CreateDatabase: %v", err)
	}
	if err := m.DeleteInstance(ctx, "srv"); err != nil {
		t.Fatalf("DeleteInstance: %v", err)
	}
	if _, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "srv"}); err != nil {
		t.Fatalf("CreateInstance again: %v", err)
	}

	dbs, err = m.ListDatabases(ctx, "srv")
	if err != nil {
		t.Fatalf("ListDatabases after recreate: %v", err)
	}
	if len(dbs) != 2 {
		t.Fatalf("got %d databases after recreate, want the 2 defaults", len(dbs))
	}
	for _, db := range dbs {
		if db.Name == "app" {
			t.Error("stale database app survived server delete")
		}
	}
}

func TestSeedDefaultDatabasesKeepsExisting(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	if _, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "srv"}); err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}

	// A database created with a default name while the server was still
	// provisioning (the reserved server already answers subresource calls)
	// must not be clobbered by the defaults.
	m.mu.Lock()
	m.databases.Set(childKey("srv", defaultPostgresDatabase), rdsdriver.Database{
		Server: "srv", Name: defaultPostgresDatabase, Charset: "UTF8", Collation: "de_DE.utf8",
	})
	m.mu.Unlock()

	m.seedDefaultDatabases("srv")

	db, err := m.GetDatabase(ctx, "srv", defaultPostgresDatabase)
	if err != nil {
		t.Fatalf("GetDatabase: %v", err)
	}
	if db.Collation != "de_DE.utf8" {
		t.Errorf("seed clobbered the existing database: collation = %q", db.Collation)
	}

	// The other default is still seeded.
	if _, err := m.GetDatabase(ctx, "srv", defaultMaintenanceDatabase); err != nil {
		t.Errorf("GetDatabase(%q): %v", defaultMaintenanceDatabase, err)
	}
}

func TestSetConfigurationValidatesParameter(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	if _, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "srv", MasterUsername: "pgadm"}); err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}

	// Unknown parameter names and empty values are both rejected (real Azure
	// 404s an unknown server parameter).
	if _, err := m.SetConfiguration(ctx, rdsdriver.ConfigurationConfig{Server: "srv", Name: "not_a_real_param", Value: "1"}); err == nil {
		t.Error("SetConfiguration with unknown parameter: expected NotFound")
	}

	if _, err := m.SetConfiguration(ctx, rdsdriver.ConfigurationConfig{Server: "srv", Name: "work_mem", Value: ""}); err == nil {
		t.Error("SetConfiguration with empty value: expected InvalidArgument")
	}

	if _, err := m.SetConfiguration(ctx, rdsdriver.ConfigurationConfig{Server: "srv", Name: "work_mem", Value: "4MB"}); err != nil {
		t.Errorf("SetConfiguration with known parameter: %v", err)
	}

	// A known-but-unset parameter returns its catalog default, not NotFound.
	def, err := m.GetConfiguration(ctx, "srv", "max_connections")
	if err != nil {
		t.Fatalf("GetConfiguration for unset known param: %v", err)
	}

	if def.Source != "system-default" || def.Value == "" {
		t.Errorf("expected catalog default for max_connections, got %+v", def)
	}

	// Both the value and the defaultValue are populated for an unset parameter.
	if def.DefaultValue != def.Value {
		t.Errorf("unset param defaultValue = %q, want %q", def.DefaultValue, def.Value)
	}

	// A user override still reports the catalog default in defaultValue.
	if _, err := m.SetConfiguration(ctx, rdsdriver.ConfigurationConfig{
		Server: "srv", Name: "max_connections", Value: "200",
	}); err != nil {
		t.Fatalf("SetConfiguration: %v", err)
	}

	overridden, err := m.GetConfiguration(ctx, "srv", "max_connections")
	if err != nil {
		t.Fatalf("GetConfiguration after override: %v", err)
	}

	if overridden.Value != "200" || overridden.DefaultValue != def.Value {
		t.Errorf("override = %+v, want value 200 and defaultValue %q", overridden, def.Value)
	}

	if _, err := m.GetConfiguration(ctx, "srv", "not_a_real_param"); err == nil {
		t.Error("GetConfiguration for unknown param: expected NotFound")
	}
}

func TestSubResourceCRUDCoverage(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	if _, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "srv", MasterUsername: "pgadm"}); err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}

	// Databases: get + delete.
	if _, err := m.CreateDatabase(ctx, rdsdriver.DatabaseConfig{Server: "srv", Name: "app"}); err != nil {
		t.Fatalf("CreateDatabase: %v", err)
	}

	if got, err := m.GetDatabase(ctx, "srv", "app"); err != nil || got.Name != "app" {
		t.Fatalf("GetDatabase: %+v %v", got, err)
	}

	if err := m.DeleteDatabase(ctx, "srv", "app"); err != nil {
		t.Fatalf("DeleteDatabase: %v", err)
	}

	if err := m.DeleteDatabase(ctx, "srv", "app"); err == nil {
		t.Error("DeleteDatabase again: expected NotFound")
	}

	// Firewall rules: get, list, delete.
	if _, err := m.CreateFirewallRule(ctx, rdsdriver.FirewallRuleConfig{Server: "srv", Name: "r", StartIPAddress: "10.0.0.1", EndIPAddress: "10.0.0.9"}); err != nil {
		t.Fatalf("CreateFirewallRule: %v", err)
	}

	if got, err := m.GetFirewallRule(ctx, "srv", "r"); err != nil || got.EndIPAddress != "10.0.0.9" {
		t.Fatalf("GetFirewallRule: %+v %v", got, err)
	}

	if rs, err := m.ListFirewallRules(ctx, "srv"); err != nil || len(rs) != 1 {
		t.Fatalf("ListFirewallRules: %d %v", len(rs), err)
	}

	if err := m.DeleteFirewallRule(ctx, "srv", "r"); err != nil {
		t.Fatalf("DeleteFirewallRule: %v", err)
	}

	if err := m.DeleteFirewallRule(ctx, "srv", "r"); err == nil {
		t.Error("DeleteFirewallRule again: expected NotFound")
	}

	// Configurations: set (known param), get, list.
	if _, err := m.SetConfiguration(ctx, rdsdriver.ConfigurationConfig{Server: "srv", Name: "max_connections", Value: "100"}); err != nil {
		t.Fatalf("SetConfiguration: %v", err)
	}

	if got, err := m.GetConfiguration(ctx, "srv", "max_connections"); err != nil || got.Value != "100" {
		t.Fatalf("GetConfiguration: %+v %v", got, err)
	}

	// List returns the full catalog (with the override applied), not just the
	// single written parameter.
	if cs, err := m.ListConfigurations(ctx, "srv"); err != nil || len(cs) < 2 {
		t.Fatalf("ListConfigurations: %d %v", len(cs), err)
	}
}

func TestGetLocationCapabilitiesCatalog(t *testing.T) {
	var capabilities rdsdriver.PostgresFlexLocationCapabilities = newTestMock()

	got, err := capabilities.GetLocationCapabilities(context.Background(), "eastus")
	requireNoError(t, err)

	assertEqual(t, "FlexibleServerCapabilities", got.Name)
	assertEqual(t, "Available", got.Status)
	assertEqual(t, true, got.GeoBackupSupported)
	assertEqual(t, true, got.ZoneRedundantHaSupported)
	assertEqual(t, true, got.ZoneRedundantHaAndGeoBackupSupported)
	assertEqual(t, 2, len(got.SupportedHAMode))
	assertEqual(t, rdsdriver.HAModeSameZone, got.SupportedHAMode[0])
	assertEqual(t, rdsdriver.HAModeZoneRedundant, got.SupportedHAMode[1])

	assertEqual(t, "Disabled", requirePostgresFlexFeature(t, got, "OfferRestricted").Status)
	for _, name := range []string{
		"ZoneRedundantHa",
		"GeoBackup",
		"ZoneRedundantHaAndGeoBackup",
		"IndexTuning",
		"OnlineResize",
		"StorageAutoGrowth",
	} {
		assertEqual(t, "Enabled", requirePostgresFlexFeature(t, got, name).Status)
	}

	versions := []string{"11", "12", "13", "14", "15", "16", "17", "18"}
	assertEqual(t, len(versions), len(got.SupportedServerVersions))
	for i, name := range versions {
		version := got.SupportedServerVersions[i]
		assertEqual(t, name, version.Name)

		expectedStatus := "Available"
		if name == "16" {
			expectedStatus = "Default"
		}
		assertEqual(t, expectedStatus, version.Status)
		assertEqual(t, len(versions)-1-i, len(version.SupportedVersionsToUpgrade))
		assertEqual(t, len(got.SupportedFeatures), len(version.SupportedFeatures))
	}

	assertEqual(t, 3, len(got.SupportedServerEditions))

	tests := []struct {
		edition          string
		defaultSKU       string
		defaultStorageMB int
		skus             []string
	}{
		{
			edition:          "Burstable",
			defaultSKU:       "Standard_B1ms",
			defaultStorageMB: 32768,
			skus: []string{
				"Standard_B1ms",
				"Standard_B2s",
				"Standard_B2ms",
				"Standard_B4ms",
				"Standard_B8ms",
				"Standard_B12ms",
				"Standard_B16ms",
				"Standard_B20ms",
			},
		},
		{
			edition:          "GeneralPurpose",
			defaultSKU:       "Standard_D4ads_v5",
			defaultStorageMB: 65536,
			skus: []string{
				"Standard_D2s_v3",
				"Standard_D4s_v3",
				"Standard_D8s_v3",
				"Standard_D16s_v3",
				"Standard_D32s_v3",
				"Standard_D48s_v3",
				"Standard_D64s_v3",
				"Standard_D2ds_v4",
				"Standard_D4ds_v4",
				"Standard_D8ds_v4",
				"Standard_D16ds_v4",
				"Standard_D32ds_v4",
				"Standard_D48ds_v4",
				"Standard_D64ds_v4",
				"Standard_D2ads_v5",
				"Standard_D4ads_v5",
				"Standard_D8ads_v5",
				"Standard_D16ads_v5",
				"Standard_D32ads_v5",
				"Standard_D48ads_v5",
				"Standard_D64ads_v5",
				"Standard_D96ads_v5",
				"Standard_D2ds_v5",
				"Standard_D4ds_v5",
				"Standard_D8ds_v5",
				"Standard_D16ds_v5",
				"Standard_D32ds_v5",
				"Standard_D48ds_v5",
				"Standard_D64ds_v5",
				"Standard_D96ds_v5",
			},
		},
		{
			edition:          "MemoryOptimized",
			defaultSKU:       "Standard_E4ads_v5",
			defaultStorageMB: 131072,
			skus: []string{
				"Standard_E2s_v3",
				"Standard_E4s_v3",
				"Standard_E8s_v3",
				"Standard_E16s_v3",
				"Standard_E32s_v3",
				"Standard_E48s_v3",
				"Standard_E64s_v3",
				"Standard_E2ds_v4",
				"Standard_E4ds_v4",
				"Standard_E8ds_v4",
				"Standard_E16ds_v4",
				"Standard_E20ds_v4",
				"Standard_E32ds_v4",
				"Standard_E48ds_v4",
				"Standard_E64ds_v4",
				"Standard_E2ads_v5",
				"Standard_E4ads_v5",
				"Standard_E8ads_v5",
				"Standard_E16ads_v5",
				"Standard_E20ads_v5",
				"Standard_E32ads_v5",
				"Standard_E48ads_v5",
				"Standard_E64ads_v5",
				"Standard_E96ads_v5",
				"Standard_E2ds_v5",
				"Standard_E4ds_v5",
				"Standard_E8ds_v5",
				"Standard_E16ds_v5",
				"Standard_E20ds_v5",
				"Standard_E32ds_v5",
				"Standard_E48ds_v5",
				"Standard_E64ds_v5",
				"Standard_E96ds_v5",
			},
		},
	}

	storageSizes := []int{
		32768, 65536, 131072, 262144, 524288, 1048576,
		2097152, 4193280, 4194304, 8388608, 16777216, 33553408,
	}
	storageTiers := []string{
		"P4", "P6", "P10", "P15", "P20", "P30",
		"P40", "P50", "P50", "P60", "P70", "P80",
	}
	storageIOPS := []int{
		120, 240, 500, 1100, 2300, 5000,
		7500, 7500, 7500, 16000, 18000, 20000,
	}
	storageTierCounts := []int{8, 7, 6, 5, 4, 3, 2, 1, 1, 3, 2, 1}

	for _, tc := range tests {
		edition := requirePostgresFlexEdition(t, got, tc.edition)
		assertEqual(t, "Available", edition.Status)
		assertEqual(t, tc.defaultSKU, edition.DefaultSKUName)
		assertEqual(t, len(tc.skus), len(edition.SupportedServerSKUs))

		for i, skuName := range tc.skus {
			sku := edition.SupportedServerSKUs[i]
			assertEqual(t, skuName, sku.Name)
			assertEqual(t, "Available", sku.Status)
			assertEqual(t, 3, len(sku.SupportedZones))
			assertEqual(t, 2, len(sku.SupportedHAMode))
		}

		managedDisk := requirePostgresFlexStorageEdition(t, edition, "ManagedDisk")
		assertEqual(t, tc.defaultStorageMB, managedDisk.DefaultStorageSizeMB)
		assertEqual(t, len(storageSizes), len(managedDisk.SupportedStorageMB))
		for i, size := range storageSizes {
			storage := managedDisk.SupportedStorageMB[i]
			assertEqual(t, size, managedDisk.SupportedStorageMB[i].StorageSizeMB)
			assertEqual(t, "Available", storage.Status)
			assertEqual(t, storageTiers[i], storage.DefaultIOPSTier)
			assertEqual(t, storageIOPS[i], storage.SupportedIOPS)
			assertEqual(t, storageTierCounts[i], len(storage.SupportedIOPSTiers))
			assertEqual(t, storageTiers[i], storage.SupportedIOPSTiers[0].Name)
		}

		largestDisk := managedDisk.SupportedStorageMB[len(managedDisk.SupportedStorageMB)-1]
		if len(largestDisk.SupportedIOPSTiers) != 1 ||
			largestDisk.SupportedIOPSTiers[0].Name != "P80" ||
			largestDisk.SupportedIOPSTiers[0].IOPS != 20000 {
			t.Fatalf("largest disk tiers = %+v", largestDisk.SupportedIOPSTiers)
		}

		managedDiskV2 := requirePostgresFlexStorageEdition(t, edition, "ManagedDiskV2")
		assertEqual(t, tc.defaultStorageMB, managedDiskV2.DefaultStorageSizeMB)
		if len(managedDiskV2.SupportedStorageMB) != 1 {
			t.Fatalf("ManagedDiskV2: got %d storage sizes, want 1", len(managedDiskV2.SupportedStorageMB))
		}

		v2 := managedDiskV2.SupportedStorageMB[0]
		assertEqual(t, 32768, v2.StorageSizeMB)
		assertEqual(t, 3000, v2.SupportedIOPS)
		assertEqual(t, 80000, v2.SupportedMaximumIOPS)
		assertEqual(t, 67108864, v2.MaximumStorageSizeMB)
		assertEqual(t, 125, v2.SupportedThroughput)
		assertEqual(t, 1200, v2.SupportedMaximumThroughput)
		assertEqual(t, "None", v2.DefaultIOPSTier)
		if len(v2.SupportedIOPSTiers) != 1 {
			t.Fatalf("ManagedDiskV2: got %d IOPS tiers, want 1", len(v2.SupportedIOPSTiers))
		}
	}

	burstable := requirePostgresFlexEdition(t, got, "Burstable")
	burstSkus := burstable.SupportedServerSKUs
	if burstSkus[0].VCores != 1 ||
		burstSkus[0].SupportedIOPS != 640 ||
		burstSkus[0].SupportedMemoryPerVcoreMB != 2048 ||
		burstSkus[1].SupportedIOPS != 1280 ||
		burstSkus[2].SupportedMemoryPerVcoreMB != 4096 ||
		burstSkus[7].VCores != 20 ||
		burstSkus[7].SupportedIOPS != 4320 {
		t.Fatalf("Burstable SKUs = %+v", burstSkus)
	}

	generalPurpose := requirePostgresFlexEdition(t, got, "GeneralPurpose")
	gpSkus := generalPurpose.SupportedServerSKUs
	if gpSkus[6].SupportedIOPS != 80000 ||
		gpSkus[21].VCores != 96 ||
		gpSkus[22].SupportedIOPS != 3750 ||
		gpSkus[29].VCores != 96 ||
		gpSkus[29].SupportedIOPS != 80000 {
		t.Fatalf("GeneralPurpose SKUs = %+v", gpSkus)
	}

	memoryOptimized := requirePostgresFlexEdition(t, got, "MemoryOptimized")
	memSkus := memoryOptimized.SupportedServerSKUs
	if memSkus[4].SupportedIOPS != 32000 ||
		memSkus[6].SupportedMemoryPerVcoreMB != 6912 ||
		memSkus[14].SupportedMemoryPerVcoreMB != 6912 ||
		memSkus[15].SupportedIOPS != 3750 ||
		memSkus[23].SupportedMemoryPerVcoreMB != 7168 ||
		memSkus[32].VCores != 96 ||
		memSkus[32].SupportedMemoryPerVcoreMB != 7168 {
		t.Fatalf("MemoryOptimized SKUs = %+v", memSkus)
	}
}

func TestGetLocationCapabilitiesReturnsFreshCatalog(t *testing.T) {
	capabilities := newTestMock()
	ctx := context.Background()

	first, err := capabilities.GetLocationCapabilities(ctx, "eastus")
	requireNoError(t, err)

	first.Name = "tampered"
	first.Status = "Unavailable"
	first.SupportedHAMode[0] = "tampered"
	first.SupportedFeatures[0].Status = "Enabled"
	first.SupportedServerEditions[0].DefaultSKUName = "tampered"
	first.SupportedServerEditions[0].SupportedServerSKUs[0].Name = "tampered"
	first.SupportedServerEditions[0].SupportedStorageEditions[0].
		SupportedStorageMB[0].StorageSizeMB = 1
	first.SupportedServerVersions[0].Name = "tampered"
	first.SupportedServerVersions[0].SupportedVersionsToUpgrade[0] = "tampered"

	second, err := capabilities.GetLocationCapabilities(ctx, "eastus")
	requireNoError(t, err)

	assertEqual(t, "FlexibleServerCapabilities", second.Name)
	assertEqual(t, "Available", second.Status)
	assertEqual(t, rdsdriver.HAModeSameZone, second.SupportedHAMode[0])
	assertEqual(t, "Disabled", second.SupportedFeatures[0].Status)
	assertEqual(t, "Standard_B1ms",
		second.SupportedServerEditions[0].DefaultSKUName)
	assertEqual(t, "Standard_B1ms",
		second.SupportedServerEditions[0].SupportedServerSKUs[0].Name)
	assertEqual(t, 32768,
		second.SupportedServerEditions[0].SupportedStorageEditions[0].
			SupportedStorageMB[0].StorageSizeMB)
	assertEqual(t, "11", second.SupportedServerVersions[0].Name)
	assertEqual(t, "12", second.SupportedServerVersions[0].SupportedVersionsToUpgrade[0])
}

func TestGetLocationCapabilitiesLocationHandling(t *testing.T) {
	capabilities := newTestMock()
	ctx := context.Background()

	if _, err := capabilities.GetLocationCapabilities(ctx, "   "); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("empty location: got %v, want InvalidArgument", err)
	}

	if _, err := capabilities.GetLocationCapabilities(ctx, "marswest"); !cerrors.IsInvalidArgument(err) || cerrors.ReasonOf(err) != reasonInvalidLocation {
		t.Fatalf("invalid location: got %v, want InvalidArgument with reason InvalidLocation", err)
	}

	got, err := capabilities.GetLocationCapabilities(ctx, "East US")
	requireNoError(t, err)
	assertEqual(t, "FlexibleServerCapabilities", got.Name)
	requirePostgresFlexEdition(t, got, "GeneralPurpose")
}

func requirePostgresFlexFeature(
	t *testing.T, capabilities *rdsdriver.PostgresFlexLocationCapability, name string,
) rdsdriver.PostgresFlexFeatureCapability {
	t.Helper()

	for i := range capabilities.SupportedFeatures {
		if capabilities.SupportedFeatures[i].Name == name {
			return capabilities.SupportedFeatures[i]
		}
	}

	t.Fatalf("feature %q not found", name)

	return rdsdriver.PostgresFlexFeatureCapability{}
}

func requirePostgresFlexEdition(
	t *testing.T, capabilities *rdsdriver.PostgresFlexLocationCapability, name string,
) rdsdriver.PostgresFlexEditionCapability {
	t.Helper()

	for i := range capabilities.SupportedServerEditions {
		if capabilities.SupportedServerEditions[i].Name == name {
			return capabilities.SupportedServerEditions[i]
		}
	}

	t.Fatalf("edition %q not found", name)

	return rdsdriver.PostgresFlexEditionCapability{}
}

func requirePostgresFlexStorageEdition(
	t *testing.T, edition rdsdriver.PostgresFlexEditionCapability, name string,
) rdsdriver.PostgresFlexStorageEditionCapability {
	t.Helper()

	for i := range edition.SupportedStorageEditions {
		if edition.SupportedStorageEditions[i].Name == name {
			return edition.SupportedStorageEditions[i]
		}
	}

	t.Fatalf("storage edition %q not found in %q", name, edition.Name)

	return rdsdriver.PostgresFlexStorageEditionCapability{}
}
