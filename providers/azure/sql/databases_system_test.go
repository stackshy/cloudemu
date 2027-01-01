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

	_, err := m.CreateDatabase(ctx, rdsdriver.DatabaseConfig{
		Server:           "srv1",
		Name:             "restored",
		CreateMode:       createModePITR,
		SourceDatabaseID: masterDatabaseName,
	})
	if !cerrors.IsInvalidArgument(err) {
		t.Fatalf("PointInTimeRestore from master: got %v, want InvalidArgument", err)
	}
	if got := cerrors.ReasonOf(err); got != rdsdriver.AzureReasonRestoreNotSupportedForSystemDB {
		t.Fatalf("PointInTimeRestore from master reason = %q, want %q",
			got, rdsdriver.AzureReasonRestoreNotSupportedForSystemDB)
	}

	if _, getErr := m.GetDatabase(ctx, "srv1", "restored"); !cerrors.IsNotFound(getErr) {
		t.Fatalf("restore target after rejected PointInTimeRestore: got %v, want NotFound", getErr)
	}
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
