package sql_test

import (
	"context"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/sql/armsql"
)

// TestSDKAzureSQLDatabaseSKUFamilyAndTier verifies that a database create which
// supplies only the service-objective (SKU) name reads back the tier, hardware
// family and vCore capacity real Azure derives from it, so armsql / az CLI /
// Resource Graph see a vCore GP_Gen5_2 as GeneralPurpose/Gen5/2 and a DTU S0 as
// Standard (not the old hardcoded GeneralPurpose for every database).
func TestSDKAzureSQLDatabaseSKUFamilyAndTier(t *testing.T) {
	servers, dbs := newSDKClients(t)
	ctx := context.Background()

	createServer(ctx, t, servers, "srv1")

	// vCore: name alone must yield tier + family + capacity.
	createDB(ctx, t, dbs, "srv1", "vcdb", &armsql.SKU{Name: to.Ptr("GP_Gen5_2")})

	got, err := dbs.Get(ctx, "rg-1", "srv1", "vcdb", nil)
	if err != nil {
		t.Fatalf("Get vcdb: %v", err)
	}

	assertSKU(t, got.Database.SKU, "GeneralPurpose", "Gen5", 2)
	assertSKU(t, got.Database.Properties.CurrentSKU, "GeneralPurpose", "Gen5", 2)

	// DTU: S0 is Standard tier, no hardware family.
	createDB(ctx, t, dbs, "srv1", "dtudb", &armsql.SKU{Name: to.Ptr("S0")})

	gotDTU, err := dbs.Get(ctx, "rg-1", "srv1", "dtudb", nil)
	if err != nil {
		t.Fatalf("Get dtudb: %v", err)
	}

	if gotDTU.Database.SKU == nil || gotDTU.Database.SKU.Tier == nil || *gotDTU.Database.SKU.Tier != "Standard" {
		t.Fatalf("dtu sku.tier = %v, want Standard", gotDTU.Database.SKU)
	}

	if gotDTU.Database.SKU.Family != nil {
		t.Fatalf("dtu sku.family = %v, want unset", *gotDTU.Database.SKU.Family)
	}
}

// TestSDKAzureSQLDatabaseVCoreServiceObjectiveAndDefault verifies that:
//   - a vCore database created with sku.name="GP_Gen5" and capacity=4 reports
//     currentServiceObjectiveName="GP_Gen5_4" with currentSku name="GP_Gen5",
//     tier="GeneralPurpose", family="Gen5", capacity=4;
//   - a database created without a sku defaults to currentSku name="GP_Gen5",
//     tier="GeneralPurpose", family="Gen5", capacity=2 and
//     currentServiceObjectiveName="GP_Gen5_2".
func TestSDKAzureSQLDatabaseVCoreServiceObjectiveAndDefault(t *testing.T) {
	servers, dbs := newSDKClients(t)
	ctx := context.Background()

	createServer(ctx, t, servers, "srv1")

	// vCore with explicit capacity and family SKU name without core count.
	createDB(ctx, t, dbs, "srv1", "v", &armsql.SKU{
		Name:     to.Ptr("GP_Gen5"),
		Capacity: to.Ptr[int32](4),
	})

	gotV, err := dbs.Get(ctx, "rg-1", "srv1", "v", nil)
	if err != nil {
		t.Fatalf("Get v: %v", err)
	}

	assertSKU(t, gotV.Database.SKU, "GeneralPurpose", "Gen5", 4)
	assertSKU(t, gotV.Database.Properties.CurrentSKU, "GeneralPurpose", "Gen5", 4)

	if gotV.Database.SKU.Name == nil || *gotV.Database.SKU.Name != "GP_Gen5" {
		t.Errorf("v sku.name = %v, want GP_Gen5", gotV.Database.SKU.Name)
	}

	if gotV.Database.Properties.CurrentSKU.Name == nil || *gotV.Database.Properties.CurrentSKU.Name != "GP_Gen5" {
		t.Errorf("v currentSku.name = %v, want GP_Gen5", gotV.Database.Properties.CurrentSKU.Name)
	}

	if gotV.Database.Properties.CurrentServiceObjectiveName == nil ||
		*gotV.Database.Properties.CurrentServiceObjectiveName != "GP_Gen5_4" {
		t.Errorf("v currentServiceObjectiveName = %v, want GP_Gen5_4",
			gotV.Database.Properties.CurrentServiceObjectiveName)
	}

	// Default database with no SKU supplied.
	createDB(ctx, t, dbs, "srv1", "d", nil)

	gotD, err := dbs.Get(ctx, "rg-1", "srv1", "d", nil)
	if err != nil {
		t.Fatalf("Get d: %v", err)
	}

	assertSKU(t, gotD.Database.SKU, "GeneralPurpose", "Gen5", 2)
	assertSKU(t, gotD.Database.Properties.CurrentSKU, "GeneralPurpose", "Gen5", 2)

	if gotD.Database.SKU.Name == nil || *gotD.Database.SKU.Name != "GP_Gen5" {
		t.Errorf("d sku.name = %v, want GP_Gen5", gotD.Database.SKU.Name)
	}

	if gotD.Database.Properties.CurrentSKU.Name == nil || *gotD.Database.Properties.CurrentSKU.Name != "GP_Gen5" {
		t.Errorf("d currentSku.name = %v, want GP_Gen5", gotD.Database.Properties.CurrentSKU.Name)
	}

	if gotD.Database.Properties.CurrentServiceObjectiveName == nil ||
		*gotD.Database.Properties.CurrentServiceObjectiveName != "GP_Gen5_2" {
		t.Errorf("d currentServiceObjectiveName = %v, want GP_Gen5_2",
			gotD.Database.Properties.CurrentServiceObjectiveName)
	}
}

// assertSKU checks a returned armsql SKU's tier/family/capacity.
func assertSKU(t *testing.T, sku *armsql.SKU, tier, family string, capacity int32) {
	t.Helper()

	if sku == nil {
		t.Fatal("sku is nil")
	}

	if sku.Tier == nil || *sku.Tier != tier {
		t.Errorf("sku.tier = %v, want %s", sku.Tier, tier)
	}

	if sku.Family == nil || *sku.Family != family {
		t.Errorf("sku.family = %v, want %s", sku.Family, family)
	}

	if sku.Capacity == nil || *sku.Capacity != capacity {
		t.Errorf("sku.capacity = %v, want %d", sku.Capacity, capacity)
	}
}
