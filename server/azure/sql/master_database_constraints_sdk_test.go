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

func TestSDKAzureSQLPointInTimeRestoreMasterTargetRejected(t *testing.T) {
	cf := newFactory(t)
	mustCreateSQLServer(t, cf)

	ctx := context.Background()
	dbs := cf.NewDatabasesClient()

	sourcePoller, err := dbs.BeginCreateOrUpdate(ctx, "rg-1", "srv1", "appdb", armsql.Database{
		Location: to.Ptr("eastus"),
		SKU:      &armsql.SKU{Name: to.Ptr("S1")},
	}, nil)
	if err == nil {
		_, err = sourcePoller.PollUntilDone(ctx, nil)
	}
	if err != nil {
		t.Fatalf("Create source database: %v", err)
	}
	source, err := dbs.Get(ctx, "rg-1", "srv1", "appdb", nil)
	if err != nil {
		t.Fatalf("Get source database: %v", err)
	}
	if source.ID == nil {
		t.Fatal("source database missing ARM ID")
	}

	poller, err := dbs.BeginCreateOrUpdate(ctx, "rg-1", "srv1", "master", armsql.Database{
		Location: to.Ptr("eastus"),
		SKU:      &armsql.SKU{Name: to.Ptr("S0")},
		Properties: &armsql.DatabaseProperties{
			CreateMode:       to.Ptr(armsql.CreateModePointInTimeRestore),
			SourceDatabaseID: source.ID,
		},
	}, nil)
	if err == nil {
		_, err = poller.PollUntilDone(ctx, nil)
	}
	if err == nil {
		t.Fatal("PointInTimeRestore targeting master: expected error")
	}

	var re *azcore.ResponseError
	if !errors.As(err, &re) {
		t.Fatalf("PointInTimeRestore targeting master: expected azcore.ResponseError, got %T: %v", err, err)
	}
	if re.StatusCode != http.StatusBadRequest {
		t.Errorf("PointInTimeRestore targeting master: status %d, want 400", re.StatusCode)
	}
	if re.ErrorCode != "RestoreIneligibleDatabaseName" {
		t.Errorf("PointInTimeRestore targeting master: code %q, want RestoreIneligibleDatabaseName", re.ErrorCode)
	}

	unchanged, err := dbs.Get(ctx, "rg-1", "srv1", "master", nil)
	if err != nil {
		t.Fatalf("Get master after rejected restore: %v", err)
	}
	assertMasterDefaults(t, unchanged.Database)
}

func TestSDKAzureSQLDatabaseCopyFromMasterRejected(t *testing.T) {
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

	poller, err := dbs.BeginCreateOrUpdate(ctx, "rg-1", "srv1", "copied", armsql.Database{
		Location: to.Ptr("eastus"),
		Properties: &armsql.DatabaseProperties{
			CreateMode:       to.Ptr(armsql.CreateModeCopy),
			SourceDatabaseID: master.ID,
		},
	}, nil)
	if err == nil {
		_, err = poller.PollUntilDone(ctx, nil)
	}
	if err == nil {
		t.Fatal("Copy from master: expected error")
	}

	var re *azcore.ResponseError
	if !errors.As(err, &re) {
		t.Fatalf("Copy from master: expected azcore.ResponseError, got %T: %v", err, err)
	}
	if re.StatusCode != http.StatusBadRequest {
		t.Errorf("Copy from master: status %d, want 400", re.StatusCode)
	}
	if re.ErrorCode != "CannotUseReservedDatabaseName" {
		t.Errorf("Copy from master: code %q, want CannotUseReservedDatabaseName", re.ErrorCode)
	}

	if _, err := dbs.Get(ctx, "rg-1", "srv1", "copied", nil); err == nil {
		t.Fatal("copy target was created despite rejected Copy")
	} else if status := statusOf(t, err); status != http.StatusNotFound {
		t.Fatalf("Get rejected copy target: status %d, want 404", status)
	}

	unchanged, err := dbs.Get(ctx, "rg-1", "srv1", "master", nil)
	if err != nil {
		t.Fatalf("Get master after rejected Copy: %v", err)
	}
	assertMasterDefaults(t, unchanged.Database)
}

func TestSDKAzureSQLMasterSKUUpdateRejected(t *testing.T) {
	cf := newFactory(t)
	mustCreateSQLServer(t, cf)

	ctx := context.Background()
	dbs := cf.NewDatabasesClient()

	poller, err := dbs.BeginCreateOrUpdate(ctx, "rg-1", "srv1", "master", armsql.Database{
		Location: to.Ptr("eastus"),
		SKU:      &armsql.SKU{Name: to.Ptr("S0")},
	}, nil)
	if err == nil {
		_, err = poller.PollUntilDone(ctx, nil)
	}
	if err == nil {
		t.Fatal("Update master SKU: expected error")
	}

	var re *azcore.ResponseError
	if !errors.As(err, &re) {
		t.Fatalf("Update master SKU: expected azcore.ResponseError, got %T: %v", err, err)
	}
	if re.StatusCode != http.StatusBadRequest {
		t.Errorf("Update master SKU: status %d, want 400", re.StatusCode)
	}
	if re.ErrorCode != "CannotUseReservedDatabaseName" {
		t.Errorf("Update master SKU: code %q, want CannotUseReservedDatabaseName", re.ErrorCode)
	}

	unchanged, err := dbs.Get(ctx, "rg-1", "srv1", "master", nil)
	if err != nil {
		t.Fatalf("Get master after rejected update: %v", err)
	}
	assertMasterDefaults(t, unchanged.Database)
}

func TestSDKAzureSQLCreateReservedMasterCasingRejected(t *testing.T) {
	cf := newFactory(t)
	mustCreateSQLServer(t, cf)

	ctx := context.Background()
	dbs := cf.NewDatabasesClient()

	poller, err := dbs.BeginCreateOrUpdate(ctx, "rg-1", "srv1", "Master", armsql.Database{
		Location: to.Ptr("eastus"),
	}, nil)
	if err == nil {
		_, err = poller.PollUntilDone(ctx, nil)
	}
	if err == nil {
		t.Fatal("Create Master database: expected error")
	}

	var re *azcore.ResponseError
	if !errors.As(err, &re) {
		t.Fatalf("Create Master database: expected azcore.ResponseError, got %T: %v", err, err)
	}
	if re.StatusCode != http.StatusBadRequest {
		t.Errorf("Create Master database: status %d, want 400", re.StatusCode)
	}
	if re.ErrorCode != "CannotUseReservedDatabaseName" {
		t.Errorf("Create Master database: code %q, want CannotUseReservedDatabaseName", re.ErrorCode)
	}

	page, err := dbs.NewListByServerPager("rg-1", "srv1", nil).NextPage(ctx)
	if err != nil {
		t.Fatalf("ListByServer: %v", err)
	}
	if len(page.Value) != 1 || page.Value[0].Name == nil || *page.Value[0].Name != "master" {
		t.Fatalf("databases after rejected Master create = %+v, want only master", page.Value)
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

	deletePoller, err := dbs.BeginDelete(ctx, "rg-1", "srv1", "master", nil)
	if err == nil {
		_, err = deletePoller.PollUntilDone(ctx, nil)
	}
	if err != nil {
		t.Fatalf("Delete master after server delete: got %v, want idempotent success", err)
	}
}
