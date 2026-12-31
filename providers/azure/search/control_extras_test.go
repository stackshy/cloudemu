package search

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/azuresearch/driver"
)

func newClockedSearchMock(fc *config.FakeClock) *Mock {
	return New(config.NewOptions(config.WithClock(fc), config.WithAccountID("sub-1"), config.WithRegion("eastus")))
}

func TestPrivateLinkResources(t *testing.T) {
	ctx := context.Background()
	m := newSnapshotTestMock()

	if _, err := m.ListPrivateLinkResources(ctx, "rg1", "missing"); !errors.IsNotFound(err) {
		t.Fatalf("missing service: got %v, want NotFound", err)
	}

	if _, err := m.CreateService(ctx, driver.ServiceConfig{Name: "srch-plr", ResourceGroup: "rg1", Location: "eastus"}); err != nil {
		t.Fatalf("CreateService: %v", err)
	}

	plrs, err := m.ListPrivateLinkResources(ctx, "rg1", "srch-plr")
	if err != nil || len(plrs) != 1 {
		t.Fatalf("ListPrivateLinkResources: %+v err=%v", plrs, err)
	}

	if plrs[0].GroupID != "searchService" || len(plrs[0].RequiredZoneNames) != 1 ||
		plrs[0].RequiredZoneNames[0] != "privatelink.search.windows.net" {
		t.Fatalf("unexpected private link resource: %+v", plrs[0])
	}
}

func TestNSPConfigurationsLifecycleSnapshotAndCascade(t *testing.T) {
	ctx := context.Background()
	src := newSnapshotTestMock()

	if _, err := src.CreateService(ctx, driver.ServiceConfig{Name: "srch-nsp", ResourceGroup: "rg1", Location: "eastus"}); err != nil {
		t.Fatalf("CreateService: %v", err)
	}

	if _, err := src.GetNSPConfiguration(ctx, "rg1", "srch-nsp", "cfg-1"); !errors.IsNotFound(err) {
		t.Fatalf("GetNSPConfiguration missing: got %v, want NotFound", err)
	}

	if err := src.ReconcileNSPConfiguration(ctx, "rg1", "srch-nsp", "cfg-1"); !errors.IsNotFound(err) {
		t.Fatalf("ReconcileNSPConfiguration missing: got %v, want NotFound", err)
	}

	if err := src.ReconcileNSPConfiguration(ctx, "rg1", "missing", "cfg-1"); !errors.IsNotFound(err) {
		t.Fatalf("ReconcileNSPConfiguration missing service: got %v, want NotFound", err)
	}

	if _, err := src.SeedNSPConfiguration("rg1", "srch-nsp", driver.NSPConfiguration{
		Name:              "cfg-1",
		ProvisioningState: "Updating",
		PerimeterID:       "/subscriptions/sub-1/resourceGroups/rg1/providers/Microsoft.Network/networkSecurityPerimeters/nsp1",
		PerimeterLocation: "eastus",
		PerimeterGUID:     "00000000-0000-0000-0000-000000000001",
		AssociationName:   "assoc-1",
		ProfileName:       "prof-1",
	}); err != nil {
		t.Fatalf("SeedNSPConfiguration: %v", err)
	}

	if err := src.ReconcileNSPConfiguration(ctx, "rg1", "srch-nsp", "cfg-1"); err != nil {
		t.Fatalf("ReconcileNSPConfiguration: %v", err)
	}

	got, err := src.GetNSPConfiguration(ctx, "rg1", "srch-nsp", "cfg-1")
	if err != nil || got.ProvisioningState != nspStateSucceeded || got.AccessMode != "Learning" {
		t.Fatalf("unexpected NSP config after reconcile: %+v err=%v", got, err)
	}

	raw, err := snapshottest.Take(ctx, src, snapshot.Options{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	dst := newSnapshotTestMock()
	if err := dst.Restore(ctx, raw); err != nil {
		t.Fatalf("restore: %v", err)
	}

	list, err := dst.ListNSPConfigurations(ctx, "rg1", "srch-nsp")
	if err != nil || len(list) != 1 || list[0].ProfileName != "prof-1" {
		t.Fatalf("restored ListNSPConfigurations: %+v err=%v", list, err)
	}

	if err := dst.DeleteService(ctx, "rg1", "srch-nsp"); err != nil {
		t.Fatalf("DeleteService: %v", err)
	}

	if _, err := dst.CreateService(ctx, driver.ServiceConfig{Name: "srch-nsp", ResourceGroup: "rg1", Location: "eastus"}); err != nil {
		t.Fatalf("recreate service: %v", err)
	}

	after, err := dst.ListNSPConfigurations(ctx, "rg1", "srch-nsp")
	if err != nil || len(after) != 0 {
		t.Fatalf("NSP configs should cascade on DeleteService, got %+v err=%v", after, err)
	}
}

func TestUpgradeServiceUsesClockAndPersists(t *testing.T) {
	ctx := context.Background()
	ts := time.Date(2026, 5, 1, 12, 30, 0, 0, time.UTC)
	fc := config.NewFakeClock(ts)
	src := newClockedSearchMock(fc)

	if _, err := src.UpgradeService(ctx, "rg1", "missing"); !errors.IsNotFound(err) {
		t.Fatalf("UpgradeService missing: got %v, want NotFound", err)
	}

	created, err := src.CreateService(ctx, driver.ServiceConfig{Name: "srch-upg", ResourceGroup: "rg1", Location: "eastus"})
	if err != nil {
		t.Fatalf("CreateService: %v", err)
	}

	if created.UpgradeAvailable != "notAvailable" || created.ServiceUpgradedAt != "" {
		t.Fatalf("unexpected initial upgrade state: %+v", created)
	}

	upgraded, err := src.UpgradeService(ctx, "rg1", "srch-upg")
	if err != nil {
		t.Fatalf("UpgradeService: %v", err)
	}

	wantTime := ts.Format(time.RFC3339)
	if upgraded.ServiceUpgradedAt != wantTime || upgraded.UpgradeAvailable != "notAvailable" {
		t.Fatalf("upgraded = %+v, want serviceUpgradedAt=%q", upgraded, wantTime)
	}

	raw, err := snapshottest.Take(ctx, src, snapshot.Options{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	dst := newClockedSearchMock(fc)
	if err := dst.Restore(ctx, raw); err != nil {
		t.Fatalf("restore: %v", err)
	}

	got, err := dst.GetService(ctx, "rg1", "srch-upg")
	if err != nil || got.ServiceUpgradedAt != wantTime {
		t.Fatalf("restored ServiceUpgradedAt mismatch: got %+v err=%v", got, err)
	}
}

func TestUsagesAndCheckNameAvailability(t *testing.T) {
	ctx := context.Background()
	m := newSnapshotTestMock()

	if _, err := m.ListUsagesBySubscription(ctx, ""); !errors.IsInvalidArgument(err) {
		t.Fatalf("empty location: got %v, want InvalidArgument", err)
	}

	if _, err := m.GetUsageBySubscriptionSKU(ctx, "eastus", "unknown"); !errors.IsNotFound(err) {
		t.Fatalf("unknown SKU: got %v, want NotFound", err)
	}

	if _, err := m.CheckNameAvailability(ctx, "srch-1", "Microsoft.Search/other"); !errors.IsInvalidArgument(err) {
		t.Fatalf("bad resource type: got %v, want InvalidArgument", err)
	}

	if _, err := m.CheckNameAvailability(ctx, "srch-1", ""); !errors.IsInvalidArgument(err) {
		t.Fatalf("empty resource type: got %v, want InvalidArgument", err)
	}

	inv, err := m.CheckNameAvailability(ctx, "a-b", "searchServices")
	if err != nil || inv.Available || inv.Reason != "Invalid" || inv.Message == "" ||
		strings.HasPrefix(inv.Message, "InvalidArgument:") {
		t.Fatalf("invalid name check: %+v err=%v", inv, err)
	}

	avail, err := m.CheckNameAvailability(ctx, "srch-u1", "searchServices")
	if err != nil || !avail.Available {
		t.Fatalf("available name check: %+v err=%v", avail, err)
	}

	if _, err := m.CreateService(ctx, driver.ServiceConfig{
		Name: "srch-u1", ResourceGroup: "rg1", Location: "East US", SKUName: "standard",
	}); err != nil {
		t.Fatalf("CreateService: %v", err)
	}

	taken, err := m.CheckNameAvailability(ctx, "srch-u1", "searchServices")
	if err != nil || taken.Available || taken.Reason != "AlreadyExists" || taken.Message != "" {
		t.Fatalf("taken name check: %+v err=%v", taken, err)
	}

	upper, err := m.CheckNameAvailability(ctx, "SRCH-U1", "searchServices")
	if err != nil || upper.Available || upper.Reason != "Invalid" || strings.HasPrefix(upper.Message, "InvalidArgument:") {
		t.Fatalf("uppercase name check: %+v err=%v", upper, err)
	}

	u, err := m.GetUsageBySubscriptionSKU(ctx, "eastus", "standard")
	if err != nil || u.CurrentValue != 1 || u.Limit != 16 {
		t.Fatalf("usage after create: %+v err=%v", u, err)
	}

	wantLimits := map[string]int32{
		"free": 1, "basic": 16, "standard": 16, "standard2": 8,
		"standard3": 6, "storage_optimized_l1": 6, "storage_optimized_l2": 6, "serverless": 100,
	}

	list, err := m.ListUsagesBySubscription(ctx, "eastus")
	if err != nil || len(list) != len(wantLimits) {
		t.Fatalf("ListUsagesBySubscription: len=%d err=%v", len(list), err)
	}

	for _, item := range list {
		if want, ok := wantLimits[item.Name]; !ok || item.Limit != want {
			t.Errorf("usage %q limit = %d, want %d", item.Name, item.Limit, want)
		}
	}

	if err := m.DeleteService(ctx, "rg1", "srch-u1"); err != nil {
		t.Fatalf("DeleteService: %v", err)
	}

	after, err := m.GetUsageBySubscriptionSKU(ctx, "eastus", "standard")
	if err != nil || after.CurrentValue != 0 {
		t.Fatalf("usage after delete: %+v err=%v", after, err)
	}
}
