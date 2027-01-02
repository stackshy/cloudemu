package sql

import (
	"context"
	"testing"

	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// TestCreateDatabaseDerivesTierFromSKUName verifies a create that supplies only
// the service-objective (SKU) name stores the tier real Azure derives from it:
// a DTU S0 is Standard (not the old hardcoded GeneralPurpose), and fills the
// vCore capacity encoded in the name.
func TestCreateDatabaseDerivesTierFromSKUName(t *testing.T) {
	tests := []struct {
		name         string
		sku          string
		wantSKU      string
		wantTier     string
		wantCapacity int
	}{
		{name: "dtu standard", sku: "S0", wantSKU: "S0", wantTier: "Standard"},
		{name: "dtu basic", sku: "Basic", wantSKU: "Basic", wantTier: "Basic"},
		{name: "dtu premium", sku: "P2", wantSKU: "P2", wantTier: "Premium"},
		{name: "vcore general purpose", sku: "GP_Gen5_4", wantSKU: "GP_Gen5", wantTier: "GeneralPurpose", wantCapacity: 4},
		{name: "vcore business critical", sku: "BC_Gen5_8", wantSKU: "BC_Gen5", wantTier: "BusinessCritical", wantCapacity: 8},
		{name: "vcore serverless", sku: "GP_S_Gen5_2", wantSKU: "GP_S_Gen5", wantTier: "GeneralPurpose", wantCapacity: 2},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestMock()
			ctx := context.Background()
			mustServer(t, m, "srv1")

			db, err := m.CreateDatabase(ctx, rdsdriver.DatabaseConfig{Server: "srv1", Name: "db1", SKUName: tc.sku})
			requireNoError(t, err)

			assertEqual(t, tc.wantSKU, db.SKUName)
			assertEqual(t, tc.wantTier, db.SKUTier)
			assertEqual(t, tc.wantCapacity, db.SKUCapacity)
			assertEqual(t, tc.sku, db.ServiceObjectiveName)
		})
	}
}

// TestCreateDatabaseDefaultSKUCapacity verifies the no-SKU default reports
// SKU name GP_Gen5 with capacity 2 and service objective GP_Gen5_2.
func TestCreateDatabaseDefaultSKUCapacity(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	mustServer(t, m, "srv1")

	db, err := m.CreateDatabase(ctx, rdsdriver.DatabaseConfig{Server: "srv1", Name: "db1"})
	requireNoError(t, err)

	assertEqual(t, "GP_Gen5", db.SKUName)
	assertEqual(t, "GeneralPurpose", db.SKUTier)
	assertEqual(t, 2, db.SKUCapacity)
	assertEqual(t, "GP_Gen5_2", db.ServiceObjectiveName)
}

// TestCreateDatabaseVCoreServiceObjective verifies a vCore database created
// with a family SKU name and explicit capacity derives a service objective name
// that includes the core count (e.g. GP_Gen5 + capacity 4 -> GP_Gen5_4), while
// keeping SKUName as GP_Gen5.
func TestCreateDatabaseVCoreServiceObjective(t *testing.T) {
	tests := []struct {
		name          string
		sku           string
		capacity      int
		wantTier      string
		wantObjective string
	}{
		{name: "gp gen5 4", sku: "GP_Gen5", capacity: 4, wantTier: "GeneralPurpose", wantObjective: "GP_Gen5_4"},
		{name: "bc gen5 2", sku: "BC_Gen5", capacity: 2, wantTier: "BusinessCritical", wantObjective: "BC_Gen5_2"},
		{name: "gp serverless 2", sku: "GP_S_Gen5", capacity: 2, wantTier: "GeneralPurpose", wantObjective: "GP_S_Gen5_2"},
		{name: "hs gen5 8", sku: "HS_Gen5", capacity: 8, wantTier: "Hyperscale", wantObjective: "HS_Gen5_8"},
		{name: "dtu s0 with capacity", sku: "S0", capacity: 10, wantTier: "Standard", wantObjective: "S0"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestMock()
			ctx := context.Background()
			mustServer(t, m, "srv1")

			db, err := m.CreateDatabase(ctx, rdsdriver.DatabaseConfig{
				Server:      "srv1",
				Name:        "db1",
				SKUName:     tc.sku,
				SKUCapacity: tc.capacity,
			})
			requireNoError(t, err)

			assertEqual(t, tc.sku, db.SKUName)
			assertEqual(t, tc.wantTier, db.SKUTier)
			assertEqual(t, tc.capacity, db.SKUCapacity)
			assertEqual(t, tc.wantObjective, db.ServiceObjectiveName)
		})
	}
}

// TestUpdateDatabaseRedeivesTierOnResize verifies a PATCH that changes the SKU
// name re-derives the tier/capacity from the new name rather than keeping the
// stale stored tier (S0 Standard → P2 Premium).
func TestUpdateDatabaseRedeivesTierOnResize(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	mustServer(t, m, "srv1")

	if _, err := m.CreateDatabase(ctx, rdsdriver.DatabaseConfig{Server: "srv1", Name: "db1", SKUName: "S0"}); err != nil {
		t.Fatalf("CreateDatabase: %v", err)
	}

	upd, err := m.UpdateDatabase(ctx, rdsdriver.DatabaseConfig{Server: "srv1", Name: "db1", SKUName: "P2"})
	requireNoError(t, err)

	assertEqual(t, "P2", upd.SKUName)
	assertEqual(t, "Premium", upd.SKUTier)

	got, err := m.GetDatabase(ctx, "srv1", "db1")
	requireNoError(t, err)
	assertEqual(t, "Premium", got.SKUTier)
}

// TestUpdateDatabaseResizesVCores verifies both ways to change the core count.
func TestUpdateDatabaseResizesVCores(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	mustServer(t, m, "srv1")

	_, err := m.CreateDatabase(ctx, rdsdriver.DatabaseConfig{Server: "srv1", Name: "db1", SKUName: "GP_Gen5_2"})
	requireNoError(t, err)

	for _, cfg := range []rdsdriver.DatabaseConfig{
		{SKUName: "GP_Gen5_8", SKUCapacity: 2},
		{SKUName: "GP_Gen5", SKUCapacity: 8},
	} {
		cfg.Server, cfg.Name = "srv1", "db1"

		upd, err := m.UpdateDatabase(ctx, cfg)
		requireNoError(t, err)
		assertEqual(t, "GP_Gen5", upd.SKUName)
		assertEqual(t, 8, upd.SKUCapacity)
		assertEqual(t, "GP_Gen5_8", upd.ServiceObjectiveName)
	}
}
