package sql

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

func TestPointInTimeRestoreFromMasterRejected(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	mustServer(t, m, "srv1")

	master, getErr := m.GetDatabase(ctx, "srv1", masterDatabaseName)
	requireNoError(t, getErr)

	cases := []struct {
		target string
		source string
	}{
		{target: "restored", source: masterDatabaseName},
		{target: "restored2", source: master.ARN},
	}
	for _, tc := range cases {
		_, err := m.CreateDatabase(ctx, rdsdriver.DatabaseConfig{
			Server:           "srv1",
			Name:             tc.target,
			SKUName:          "S0",
			CreateMode:       createModePITR,
			SourceDatabaseID: tc.source,
		})
		if !cerrors.IsInvalidArgument(err) {
			t.Fatalf("PointInTimeRestore from master to %q: got %v, want InvalidArgument", tc.target, err)
		}
		if got := cerrors.ReasonOf(err); got != rdsdriver.AzureReasonRestoreNotSupportedForSystemDB {
			t.Fatalf("PointInTimeRestore from master to %q reason = %q, want %q",
				tc.target, got, rdsdriver.AzureReasonRestoreNotSupportedForSystemDB)
		}
	}

	if _, getErr := m.GetDatabase(ctx, "srv1", "restored"); !cerrors.IsNotFound(getErr) {
		t.Fatalf("restore target after rejected PointInTimeRestore: got %v, want NotFound", getErr)
	}
	if _, getErr := m.GetDatabase(ctx, "srv1", "restored2"); !cerrors.IsNotFound(getErr) {
		t.Fatalf("second restore target after rejected PointInTimeRestore: got %v, want NotFound", getErr)
	}

	master, getErr = m.GetDatabase(ctx, "srv1", masterDatabaseName)
	requireNoError(t, getErr)
	assertEqual(t, masterDatabaseSKUName, master.SKUName)
	assertEqual(t, masterDatabaseSKUTier, master.SKUTier)
}

func TestPointInTimeRestoreReservedTargetRejected(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	mustServer(t, m, "srv1")

	_, err := m.CreateDatabase(ctx, rdsdriver.DatabaseConfig{
		Server:  "srv1",
		Name:    "appdb",
		SKUName: "S1",
	})
	requireNoError(t, err)

	for _, target := range []string{masterDatabaseName, "Master"} {
		_, err := m.CreateDatabase(ctx, rdsdriver.DatabaseConfig{
			Server:           "srv1",
			Name:             target,
			SKUName:          "S0",
			CreateMode:       createModePITR,
			SourceDatabaseID: "appdb",
		})
		if !cerrors.IsInvalidArgument(err) {
			t.Fatalf("PointInTimeRestore to reserved target %q: got %v, want InvalidArgument", target, err)
		}
		if got := cerrors.ReasonOf(err); got != rdsdriver.AzureReasonRestoreIneligibleDatabaseName {
			t.Fatalf("PointInTimeRestore to reserved target %q reason = %q, want %q",
				target, got, rdsdriver.AzureReasonRestoreIneligibleDatabaseName)
		}
	}

	if _, getErr := m.GetDatabase(ctx, "srv1", "Master"); !cerrors.IsNotFound(getErr) {
		t.Fatalf("mixed-case master after rejected restore: got %v, want NotFound", getErr)
	}

	master, getErr := m.GetDatabase(ctx, "srv1", masterDatabaseName)
	requireNoError(t, getErr)
	assertEqual(t, masterDatabaseSKUName, master.SKUName)
	assertEqual(t, masterDatabaseSKUTier, master.SKUTier)
}

func TestCopySystemMasterRejected(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	mustServer(t, m, "srv1")

	master, err := m.GetDatabase(ctx, "srv1", masterDatabaseName)
	requireNoError(t, err)

	cases := []struct {
		name   string
		source string
	}{
		{name: "bare", source: masterDatabaseName},
		{name: "arm", source: master.ARN},
	}
	for _, tc := range cases {
		target := "copy-" + tc.name
		_, err := m.CreateDatabase(ctx, rdsdriver.DatabaseConfig{
			Server:           "srv1",
			Name:             target,
			CreateMode:       createModeCopy,
			SourceDatabaseID: tc.source,
		})
		if !cerrors.IsInvalidArgument(err) {
			t.Fatalf("Copy from master (%s): got %v, want InvalidArgument", tc.name, err)
		}
		if got := cerrors.ReasonOf(err); got != rdsdriver.AzureReasonCannotUseReservedDatabaseName {
			t.Fatalf("Copy from master (%s) reason = %q, want %q",
				tc.name, got, rdsdriver.AzureReasonCannotUseReservedDatabaseName)
		}
		if _, getErr := m.GetDatabase(ctx, "srv1", target); !cerrors.IsNotFound(getErr) {
			t.Fatalf("copy target %q after rejected Copy: got %v, want NotFound", target, getErr)
		}
	}

	master, err = m.GetDatabase(ctx, "srv1", masterDatabaseName)
	requireNoError(t, err)
	assertEqual(t, masterDatabaseSKUName, master.SKUName)
	assertEqual(t, masterDatabaseSKUTier, master.SKUTier)
}

func TestCopyLegacyUserMasterAllowed(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	mustServer(t, m, "srv1")

	// A snapshot from before master became server-managed may carry a
	// user-created Master record without the system Kind.
	m.databases.Set(dbKey("srv1", "Master"), rdsdriver.Database{
		Server:      "srv1",
		Name:        "Master",
		SKUName:     "S3",
		SKUTier:     "Standard",
		SKUCapacity: 100,
		Collation:   "SQL_Latin1_General_CP1_CS_AS",
	})

	copied, err := m.CreateDatabase(ctx, rdsdriver.DatabaseConfig{
		Server:           "srv1",
		Name:             "legacy-copy",
		CreateMode:       createModeCopy,
		SourceDatabaseID: "Master",
	})
	requireNoError(t, err)
	assertEqual(t, "", copied.Kind)
	assertEqual(t, "S3", copied.SKUName)
	assertEqual(t, "Standard", copied.SKUTier)
	assertEqual(t, 100, copied.SKUCapacity)
	assertEqual(t, "SQL_Latin1_General_CP1_CS_AS", copied.Collation)
}

func TestCreateDatabaseReservedMasterCasingRejected(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	mustServer(t, m, "srv1")

	_, err := m.CreateDatabase(ctx, rdsdriver.DatabaseConfig{Server: "srv1", Name: "Master"})
	if !cerrors.IsInvalidArgument(err) {
		t.Fatalf("CreateDatabase Master: got %v, want InvalidArgument", err)
	}
	if got := cerrors.ReasonOf(err); got != rdsdriver.AzureReasonCannotUseReservedDatabaseName {
		t.Fatalf("CreateDatabase Master reason = %q, want %q",
			got, rdsdriver.AzureReasonCannotUseReservedDatabaseName)
	}

	if _, getErr := m.GetDatabase(ctx, "srv1", "Master"); !cerrors.IsNotFound(getErr) {
		t.Fatalf("Get Master after rejected create: got %v, want NotFound", getErr)
	}

	list, listErr := m.ListDatabases(ctx, "srv1")
	requireNoError(t, listErr)
	assertEqual(t, 1, len(list))
	assertEqual(t, masterDatabaseName, list[0].Name)
}

func TestDeleteMasterDatabaseRejectedButServerDeleteCascades(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	mustServer(t, m, "srv1")

	err := m.DeleteDatabase(ctx, "srv1", masterDatabaseName)
	if !cerrors.IsInvalidArgument(err) {
		t.Fatalf("DeleteDatabase master: got %v, want InvalidArgument", err)
	}
	if got := cerrors.ReasonOf(err); got != rdsdriver.AzureReasonCannotUseReservedDatabaseName {
		t.Fatalf("DeleteDatabase master reason = %q, want %q",
			got, rdsdriver.AzureReasonCannotUseReservedDatabaseName)
	}

	if err := m.DeleteDatabase(ctx, "srv1", "MASTER"); !cerrors.IsNotFound(err) {
		t.Fatalf("DeleteDatabase absent MASTER: got %v, want NotFound", err)
	}

	if _, err := m.GetDatabase(ctx, "srv1", masterDatabaseName); err != nil {
		t.Fatalf("master after rejected delete: %v", err)
	}

	requireNoError(t, m.DeleteCluster(ctx, "srv1"))
	if _, err := m.GetDatabase(ctx, "srv1", masterDatabaseName); !cerrors.IsNotFound(err) {
		t.Fatalf("master after server delete: got %v, want NotFound", err)
	}

	if err := m.DeleteDatabase(ctx, "srv1", masterDatabaseName); !cerrors.IsNotFound(err) {
		t.Fatalf("DeleteDatabase master after server delete: got %v, want NotFound", err)
	}
}

func TestUpdateSystemMasterRejectsComputeStorageAndPoolChanges(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	mustServer(t, m, "srv1")

	if _, err := m.CreateElasticPool(ctx, rdsdriver.ElasticPoolConfig{Server: "srv1", Name: "pool1"}); err != nil {
		t.Fatalf("CreateElasticPool: %v", err)
	}

	master, err := m.GetDatabase(ctx, "srv1", masterDatabaseName)
	requireNoError(t, err)

	base := rdsdriver.DatabaseConfig{
		Server:                  master.Server,
		Name:                    master.Name,
		Charset:                 master.Charset,
		Collation:               master.Collation,
		Location:                master.Location,
		Tags:                    master.Tags,
		SKUName:                 master.SKUName,
		SKUTier:                 master.SKUTier,
		SKUCapacity:             master.SKUCapacity,
		ZoneRedundant:           master.ZoneRedundant,
		ElasticPoolID:           master.ElasticPoolID,
		MaxSizeBytes:            master.MaxSizeBytes,
		BackupStorageRedundancy: master.BackupStorageRedundancy,
		ReadScale:               master.ReadScale,
	}

	cases := []struct {
		name   string
		mutate func(*rdsdriver.DatabaseConfig)
	}{
		{name: "sku", mutate: func(cfg *rdsdriver.DatabaseConfig) { cfg.SKUName = "S0" }},
		{name: "size", mutate: func(cfg *rdsdriver.DatabaseConfig) { cfg.MaxSizeBytes++ }},
		{name: "elastic pool", mutate: func(cfg *rdsdriver.DatabaseConfig) { cfg.ElasticPoolID = "pool1" }},
	}

	for _, tc := range cases {
		cfg := base
		tc.mutate(&cfg)

		_, err := m.UpdateDatabase(ctx, cfg)
		if !cerrors.IsInvalidArgument(err) {
			t.Fatalf("UpdateDatabase master %s: got %v, want InvalidArgument", tc.name, err)
		}
		if got := cerrors.ReasonOf(err); got != rdsdriver.AzureReasonCannotUseReservedDatabaseName {
			t.Fatalf("UpdateDatabase master %s reason = %q, want %q",
				tc.name, got, rdsdriver.AzureReasonCannotUseReservedDatabaseName)
		}
	}

	got, err := m.GetDatabase(ctx, "srv1", masterDatabaseName)
	requireNoError(t, err)
	assertEqual(t, masterDatabaseSKUName, got.SKUName)
	assertEqual(t, masterDatabaseSKUTier, got.SKUTier)
	assertEqual(t, masterDatabaseMaxSizeBytes, got.MaxSizeBytes)
	assertEqual(t, "", got.ElasticPoolID)

	tagged := base
	tagged.Tags = map[string]string{"team": "platform"}

	updated, err := m.UpdateDatabase(ctx, tagged)
	requireNoError(t, err)
	assertEqual(t, "platform", updated.Tags["team"])
	assertEqual(t, masterDatabaseSKUName, updated.SKUName)
}

func TestDeleteLegacyUserMasterDatabaseAfterSnapshotRestore(t *testing.T) {
	ctx := context.Background()
	src := newTestMock()
	mustServer(t, src, "srv1")

	// Simulate a snapshot taken before master became server-managed: it holds
	// only a user-created "Master" database whose Kind was not set.
	if !src.databases.Delete(dbKey("srv1", masterDatabaseName)) {
		t.Fatal("expected created server to have a removable master record")
	}
	src.databases.Set(dbKey("srv1", "Master"), rdsdriver.Database{
		Server:  "srv1",
		Name:    "Master",
		SKUName: "S0",
		SKUTier: "Standard",
	})

	data, err := snapshottest.Take(ctx, src, snapshot.Options{})
	requireNoError(t, err)

	dst := newTestMock()
	requireNoError(t, dst.Restore(ctx, data))

	systemMaster, err := dst.GetDatabase(ctx, "srv1", masterDatabaseName)
	requireNoError(t, err)
	assertEqual(t, masterDatabaseKind, systemMaster.Kind)

	legacyMaster, err := dst.GetDatabase(ctx, "srv1", "Master")
	requireNoError(t, err)
	assertEqual(t, "", legacyMaster.Kind)

	requireNoError(t, dst.DeleteDatabase(ctx, "srv1", "Master"))
	if _, err := dst.GetDatabase(ctx, "srv1", "Master"); !cerrors.IsNotFound(err) {
		t.Fatalf("legacy Master after delete: got %v, want NotFound", err)
	}

	systemMaster, err = dst.GetDatabase(ctx, "srv1", masterDatabaseName)
	requireNoError(t, err)
	assertEqual(t, masterDatabaseKind, systemMaster.Kind)
}
