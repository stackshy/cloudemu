package sql_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/sql/armsql"
)

func TestSDKAzureSQLNewServerHasMasterDatabase(t *testing.T) {
	cf := newFactory(t)
	mustCreateSQLServer(t, cf)

	ctx := context.Background()
	dbs := cf.NewDatabasesClient()

	got, err := dbs.Get(ctx, "rg-1", "srv1", "master", nil)
	if err != nil {
		t.Fatalf("Get master: %v", err)
	}

	if got.Name == nil || *got.Name != "master" {
		t.Fatalf("got master name %v, want master", got.Name)
	}

	if got.Kind == nil || *got.Kind != "v12.0,system" {
		t.Fatalf("got master kind %v, want v12.0,system", got.Kind)
	}

	assertMasterDefaults(t, got.Database)

	page, err := dbs.NewListByServerPager("rg-1", "srv1", nil).NextPage(ctx)
	if err != nil {
		t.Fatalf("ListByServer: %v", err)
	}

	if len(page.Value) != 1 {
		t.Fatalf("got %d databases, want 1", len(page.Value))
	}

	if page.Value[0].Name == nil || *page.Value[0].Name != "master" {
		t.Fatalf("got listed name %v, want master", page.Value[0].Name)
	}

	if page.Value[0].Kind == nil || *page.Value[0].Kind != "v12.0,system" {
		t.Fatalf("got listed kind %v, want v12.0,system", page.Value[0].Kind)
	}

	assertMasterDefaults(t, *page.Value[0])

	delPoller, err := cf.NewServersClient().BeginDelete(ctx, "rg-1", "srv1", nil)
	if err != nil {
		t.Fatalf("server BeginDelete: %v", err)
	}

	if _, err := delPoller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("server delete PollUntilDone: %v", err)
	}

	if _, err := dbs.Get(ctx, "rg-1", "srv1", "master", nil); err == nil {
		t.Fatal("Get master after server delete: expected NotFound")
	} else if status := statusOf(t, err); status != http.StatusNotFound {
		t.Fatalf("Get master after server delete: status %d, want 404", status)
	}
}

func assertMasterDefaults(t *testing.T, db armsql.Database) {
	t.Helper()

	if db.SKU == nil || db.SKU.Name == nil || *db.SKU.Name != "System0" {
		t.Fatalf("master sku.name = %v, want System0", db.SKU)
	}

	if db.SKU.Tier == nil || *db.SKU.Tier != "System" {
		t.Fatalf("master sku.tier = %v, want System", db.SKU.Tier)
	}

	if db.Properties == nil {
		t.Fatal("master properties are nil")
	}

	if db.Properties.CurrentSKU == nil || db.Properties.CurrentSKU.Name == nil ||
		*db.Properties.CurrentSKU.Name != "System0" {
		t.Fatalf("master properties.currentSku.name = %v, want System0",
			db.Properties.CurrentSKU)
	}

	if db.Properties.MaxSizeBytes == nil || *db.Properties.MaxSizeBytes != 32212254720 {
		t.Fatalf("master maxSizeBytes = %v, want 32212254720", db.Properties.MaxSizeBytes)
	}

	if db.Properties.Collation == nil || *db.Properties.Collation != "SQL_Latin1_General_CP1_CI_AS" {
		t.Fatalf("master collation = %v, want SQL_Latin1_General_CP1_CI_AS",
			db.Properties.Collation)
	}

	if db.Properties.RequestedBackupStorageRedundancy == nil ||
		*db.Properties.RequestedBackupStorageRedundancy != armsql.BackupStorageRedundancyLocal {
		t.Fatalf("master requestedBackupStorageRedundancy = %v, want Local",
			db.Properties.RequestedBackupStorageRedundancy)
	}

	if db.Properties.CurrentBackupStorageRedundancy == nil ||
		*db.Properties.CurrentBackupStorageRedundancy != armsql.BackupStorageRedundancyLocal {
		t.Fatalf("master currentBackupStorageRedundancy = %v, want Local",
			db.Properties.CurrentBackupStorageRedundancy)
	}

	if db.Properties.ReadScale == nil || *db.Properties.ReadScale != armsql.DatabaseReadScaleDisabled {
		t.Fatalf("master readScale = %v, want Disabled", db.Properties.ReadScale)
	}
}
