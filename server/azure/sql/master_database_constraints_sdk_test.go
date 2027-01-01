package sql_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/sql/armsql"
)

func TestSDKAzureSQLPointInTimeRestoreFromMasterRejected(t *testing.T) {
	cf := newFactory(t)
	mustCreateSQLServer(t, cf)

	ctx := context.Background()
	dbs := cf.NewDatabasesClient()

	master, err := dbs.Get(ctx, "rg-1", "srv1", "master", nil)
	if err != nil {
		t.Fatalf("Get master: %v", err)
	}
	if master.ID == nil {
		t.Fatal("master database missing ARM ID")
	}

	poller, err := dbs.BeginCreateOrUpdate(ctx, "rg-1", "srv1", "restored", armsql.Database{
		Location: to.Ptr("eastus"),
		Properties: &armsql.DatabaseProperties{
			CreateMode:       to.Ptr(armsql.CreateModePointInTimeRestore),
			SourceDatabaseID: master.ID,
		},
	}, nil)
	if err == nil {
		_, err = poller.PollUntilDone(ctx, nil)
	}
	if err == nil {
		t.Fatal("PointInTimeRestore from master: expected error")
	}

	var re *azcore.ResponseError
	if !errors.As(err, &re) {
		t.Fatalf("PointInTimeRestore from master: expected azcore.ResponseError, got %T: %v", err, err)
	}
	if re.StatusCode != http.StatusBadRequest {
		t.Errorf("PointInTimeRestore from master: status %d, want 400", re.StatusCode)
	}
	if re.ErrorCode != "RestoreNotSupportedForSystemDb" {
		t.Errorf("PointInTimeRestore from master: code %q, want RestoreNotSupportedForSystemDb", re.ErrorCode)
	}

	if _, err := dbs.Get(ctx, "rg-1", "srv1", "restored", nil); err == nil {
		t.Fatal("restore target was created despite rejected PointInTimeRestore")
	} else if status := statusOf(t, err); status != http.StatusNotFound {
		t.Fatalf("Get rejected restore target: status %d, want 404", status)
	}
}

func TestSDKAzureSQLDeleteMasterRejectedButServerDeleteCascades(t *testing.T) {
	cf := newFactory(t)
	mustCreateSQLServer(t, cf)

	ctx := context.Background()
	dbs := cf.NewDatabasesClient()

	poller, err := dbs.BeginDelete(ctx, "rg-1", "srv1", "master", nil)
	if err == nil {
		_, err = poller.PollUntilDone(ctx, nil)
	}
	if err == nil {
		t.Fatal("Delete master: expected error")
	}

	var re *azcore.ResponseError
	if !errors.As(err, &re) {
		t.Fatalf("Delete master: expected azcore.ResponseError, got %T: %v", err, err)
	}
	if re.StatusCode != http.StatusBadRequest {
		t.Errorf("Delete master: status %d, want 400", re.StatusCode)
	}
	if re.ErrorCode != "CannotUseReservedDatabaseName" {
		t.Errorf("Delete master: code %q, want CannotUseReservedDatabaseName", re.ErrorCode)
	}

	if _, err := dbs.Get(ctx, "rg-1", "srv1", "master", nil); err != nil {
		t.Fatalf("Get master after rejected delete: %v", err)
	}

	serverPoller, err := cf.NewServersClient().BeginDelete(ctx, "rg-1", "srv1", nil)
	if err != nil {
		t.Fatalf("server BeginDelete: %v", err)
	}
	if _, err := serverPoller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("server delete PollUntilDone: %v", err)
	}

	if _, err := dbs.Get(ctx, "rg-1", "srv1", "master", nil); err == nil {
		t.Fatal("Get master after server delete: expected NotFound")
	} else if status := statusOf(t, err); status != http.StatusNotFound {
		t.Fatalf("Get master after server delete: status %d, want 404", status)
	}
}
