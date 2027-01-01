package sql

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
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

	for _, name := range []string{masterDatabaseName, "MASTER"} {
		err := m.DeleteDatabase(ctx, "srv1", name)
		if !cerrors.IsInvalidArgument(err) {
			t.Fatalf("DeleteDatabase %q: got %v, want InvalidArgument", name, err)
		}
		if got := cerrors.ReasonOf(err); got != rdsdriver.AzureReasonCannotUseReservedDatabaseName {
			t.Fatalf("DeleteDatabase %q reason = %q, want %q",
				name, got, rdsdriver.AzureReasonCannotUseReservedDatabaseName)
		}
	}

	if _, err := m.GetDatabase(ctx, "srv1", masterDatabaseName); err != nil {
		t.Fatalf("master after rejected delete: %v", err)
	}

	requireNoError(t, m.DeleteCluster(ctx, "srv1"))
	if _, err := m.GetDatabase(ctx, "srv1", masterDatabaseName); !cerrors.IsNotFound(err) {
		t.Fatalf("master after server delete: got %v, want NotFound", err)
	}
}
