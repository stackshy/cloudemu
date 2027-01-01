package purview_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/azure/purview"
	"github.com/stackshy/cloudemu/v2/services/purview/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func newMock() *purview.Mock {
	return purview.New(config.NewOptions())
}

func ptr(s string) *string { return &s }

func standardInput() *driver.Input {
	return &driver.Input{
		Tags:                 map[string]string{"env": "dev"},
		Identity:             &driver.Identity{Type: "SystemAssigned"},
		PublicNetworkAccess:  ptr("Enabled"),
		ManagedEventHubState: ptr("Enabled"),
	}
}

func createStd(t *testing.T, m *purview.Mock) driver.Account {
	t.Helper()

	s, isNew, err := m.CreateOrUpdate(context.Background(), "sub", "rg", "pv1", "East US", standardInput())
	if err != nil || !isNew {
		t.Fatalf("create: err=%v isNew=%v", err, isNew)
	}

	return s
}

func TestCreateComputesStableFields(t *testing.T) {
	m := newMock()
	created := createStd(t, m)

	if created.ProvisioningState != "Succeeded" {
		t.Errorf("provisioningState = %q, want Succeeded", created.ProvisioningState)
	}

	if created.Endpoints == nil ||
		created.Endpoints.Catalog != "https://pv1.purview.azure.com/catalog" ||
		created.Endpoints.Guardian != "https://pv1.purview.azure.com/guardian" ||
		created.Endpoints.Scan != "https://pv1.purview.azure.com/scan" {
		t.Errorf("endpoints = %+v", created.Endpoints)
	}

	if created.ManagedResourceGroupName != "managed-rg-pv1" {
		t.Errorf("managedResourceGroupName = %q, want managed-rg-pv1", created.ManagedResourceGroupName)
	}

	if created.ManagedResources == nil ||
		created.ManagedResources.ResourceGroup != "/subscriptions/sub/resourceGroups/managed-rg-pv1" ||
		!strings.HasPrefix(created.ManagedResources.StorageAccount,
			"/subscriptions/sub/resourceGroups/managed-rg-pv1/providers/Microsoft.Storage/storageAccounts/scan") ||
		!strings.HasPrefix(created.ManagedResources.EventHubNamespace,
			"/subscriptions/sub/resourceGroups/managed-rg-pv1/providers/Microsoft.EventHub/namespaces/Atlas-") {
		t.Errorf("managedResources = %+v", created.ManagedResources)
	}

	if created.Sku == nil || created.Sku.Name != "Standard" || created.Sku.Capacity != 1 {
		t.Errorf("sku = %+v, want {Standard 1}", created.Sku)
	}

	if created.PublicNetworkAccess != "Enabled" || created.ManagedEventHubState != "Enabled" {
		t.Errorf("toggles = %q/%q", created.PublicNetworkAccess, created.ManagedEventHubState)
	}

	if created.Identity == nil || created.Identity.PrincipalID == "" || created.Identity.TenantID == "" {
		t.Errorf("system identity ids not minted: %+v", created.Identity)
	}
}

func TestDefaults(t *testing.T) {
	s, _, err := newMock().CreateOrUpdate(context.Background(), "sub", "rg", "pv0", "eastus", &driver.Input{})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	if s.PublicNetworkAccess != "Enabled" {
		t.Errorf("default publicNetworkAccess = %q, want Enabled", s.PublicNetworkAccess)
	}

	if s.ManagedEventHubState != "Disabled" {
		t.Errorf("default managedEventHubState = %q, want Disabled", s.ManagedEventHubState)
	}

	if s.Sku == nil || s.Sku.Name != "Standard" || s.Sku.Capacity != 1 {
		t.Errorf("default sku = %+v", s.Sku)
	}
}

func TestExplicitManagedResourceGroupName(t *testing.T) {
	s, _, err := newMock().CreateOrUpdate(context.Background(), "sub", "rg", "pv9", "eastus", &driver.Input{
		ManagedResourceGroupName: ptr("custom-mrg"),
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	if s.ManagedResourceGroupName != "custom-mrg" {
		t.Errorf("managedResourceGroupName = %q, want custom-mrg", s.ManagedResourceGroupName)
	}

	if s.ManagedResources.ResourceGroup != "/subscriptions/sub/resourceGroups/custom-mrg" {
		t.Errorf("managedResources.resourceGroup = %q", s.ManagedResources.ResourceGroup)
	}
}

func TestManagedResourceGroupNameImmutableOnUpdate(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	created, _, err := m.CreateOrUpdate(ctx, "sub", "rg", "pv1", "East US", &driver.Input{})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	// A subsequent update supplying a different managed resource group name must
	// be ignored (ForceNew in the real API); the computed managedResources must
	// not shift.
	updated, _, err := m.CreateOrUpdate(ctx, "sub", "rg", "pv1", "East US", &driver.Input{
		ManagedResourceGroupName: ptr("HACKED-rg"),
	})
	if err != nil {
		t.Fatalf("update: %v", err)
	}

	if updated.ManagedResourceGroupName != created.ManagedResourceGroupName {
		t.Errorf("managedResourceGroupName changed on update: %q -> %q",
			created.ManagedResourceGroupName, updated.ManagedResourceGroupName)
	}

	if updated.ManagedResources.ResourceGroup != created.ManagedResources.ResourceGroup {
		t.Errorf("managedResources.resourceGroup changed on update: %q -> %q",
			created.ManagedResources.ResourceGroup, updated.ManagedResources.ResourceGroup)
	}
}

func TestListKeysStable(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	createStd(t, m)

	k1, err := m.ListKeys(ctx, "sub", "rg", "pv1")
	if err != nil {
		t.Fatalf("listkeys: %v", err)
	}

	k2, _ := m.ListKeys(ctx, "sub", "rg", "pv1")
	if k1 != k2 {
		t.Errorf("keys drifted: %+v vs %+v", k1, k2)
	}

	if !strings.HasPrefix(k1.AtlasKafkaPrimaryEndpoint, "Endpoint=sb://atlas-") ||
		k1.AtlasKafkaPrimaryEndpoint == k1.AtlasKafkaSecondaryEndpoint {
		t.Errorf("kafka endpoints = %+v", k1)
	}

	if _, err := m.ListKeys(ctx, "sub", "rg", "missing"); !cerrors.IsNotFound(err) {
		t.Errorf("listkeys missing err = %v, want NotFound", err)
	}
}

func TestGetStableAcrossReadsAndUpdates(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	created := createStd(t, m)

	got1, err := m.Get(ctx, "sub", "rg", "pv1")
	if err != nil {
		t.Fatalf("get: %v", err)
	}

	// A tag-only PATCH must not move any computed field.
	updated, _, err := m.CreateOrUpdate(ctx, "sub", "rg", "pv1", "East US", &driver.Input{
		Tags: map[string]string{"env": "prod"},
	})
	if err != nil {
		t.Fatalf("update: %v", err)
	}

	for _, tc := range []struct {
		name    string
		a, b, c string
	}{
		{"catalog", created.Endpoints.Catalog, got1.Endpoints.Catalog, updated.Endpoints.Catalog},
		{"storageAccount", created.ManagedResources.StorageAccount, got1.ManagedResources.StorageAccount, updated.ManagedResources.StorageAccount},
		{"eventHubNamespace", created.ManagedResources.EventHubNamespace, got1.ManagedResources.EventHubNamespace, updated.ManagedResources.EventHubNamespace},
		{"managedRG", created.ManagedResourceGroupName, got1.ManagedResourceGroupName, updated.ManagedResourceGroupName},
		{"principalId", created.Identity.PrincipalID, got1.Identity.PrincipalID, updated.Identity.PrincipalID},
		{"tenantId", created.Identity.TenantID, got1.Identity.TenantID, updated.Identity.TenantID},
	} {
		if tc.a != tc.b || tc.b != tc.c {
			t.Errorf("%s drifted: create=%q get=%q update=%q", tc.name, tc.a, tc.b, tc.c)
		}
	}

	// PATCH replaced tags and preserved identity + toggles (omitted).
	if updated.Tags["env"] != "prod" || len(updated.Tags) != 1 {
		t.Errorf("tags not replaced: %v", updated.Tags)
	}

	if updated.Identity == nil {
		t.Errorf("identity wiped by tag-only patch")
	}

	if updated.ManagedEventHubState != "Enabled" {
		t.Errorf("managedEventHubState drifted on tag-only patch: %q", updated.ManagedEventHubState)
	}
}

func TestPatchMergesFields(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	createStd(t, m)

	// PATCH only the public-network toggle → managedEventHubState preserved.
	updated, _, err := m.CreateOrUpdate(ctx, "sub", "rg", "pv1", "East US", &driver.Input{
		PublicNetworkAccess: ptr("Disabled"),
	})
	if err != nil {
		t.Fatalf("patch: %v", err)
	}

	if updated.PublicNetworkAccess != "Disabled" {
		t.Errorf("publicNetworkAccess = %q, want Disabled", updated.PublicNetworkAccess)
	}

	if updated.ManagedEventHubState != "Enabled" {
		t.Errorf("managedEventHubState not preserved: %q", updated.ManagedEventHubState)
	}
}

func TestExplicitNoneClearsIdentity(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	createStd(t, m)

	updated, _, err := m.CreateOrUpdate(ctx, "sub", "rg", "pv1", "East US", &driver.Input{
		Identity: &driver.Identity{Type: "None"},
	})
	if err != nil {
		t.Fatalf("patch: %v", err)
	}

	if updated.Identity != nil {
		t.Errorf("identity = %+v, want nil after None", updated.Identity)
	}
}

func TestUserAssignedIdentity(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	uaID := "/subscriptions/sub/resourceGroups/rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/uai1"
	s, _, err := m.CreateOrUpdate(ctx, "sub", "rg", "pv2", "eastus", &driver.Input{
		Identity: &driver.Identity{
			Type:         "UserAssigned",
			UserAssigned: map[string]driver.UserAssignedValue{uaID: {}},
		},
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	v, ok := s.Identity.UserAssigned[uaID]
	if !ok || v.PrincipalID == "" || v.ClientID == "" {
		t.Errorf("user-assigned ids not minted: %+v", s.Identity.UserAssigned)
	}

	if s.Identity.PrincipalID != "" || s.Identity.TenantID != "" {
		t.Errorf("unexpected system ids on user-assigned identity: %+v", s.Identity)
	}
}

func TestGetNotFound(t *testing.T) {
	_, err := newMock().Get(context.Background(), "sub", "rg", "missing")
	if !cerrors.IsNotFound(err) {
		t.Errorf("err = %v, want NotFound", err)
	}
}

func TestDeleteIdempotent(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	createStd(t, m)

	existed, err := m.Delete(ctx, "sub", "rg", "pv1")
	if err != nil || !existed {
		t.Fatalf("first delete: err=%v existed=%v", err, existed)
	}

	existed, err = m.Delete(ctx, "sub", "rg", "pv1")
	if err != nil || existed {
		t.Fatalf("second delete: err=%v existed=%v, want existed=false", err, existed)
	}
}

func TestListAndPurge(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	for _, n := range []string{"a", "b"} {
		if _, _, err := m.CreateOrUpdate(ctx, "sub", "rg", n, "eastus", &driver.Input{}); err != nil {
			t.Fatalf("create %s: %v", n, err)
		}
	}

	if _, _, err := m.CreateOrUpdate(ctx, "sub", "rg2", "c", "eastus", &driver.Input{}); err != nil {
		t.Fatalf("create c: %v", err)
	}

	byRG, _ := m.ListByResourceGroup(ctx, "sub", "rg")
	if len(byRG) != 2 {
		t.Errorf("ListByResourceGroup = %d, want 2", len(byRG))
	}

	bySub, _ := m.ListBySubscription(ctx, "sub")
	if len(bySub) != 3 {
		t.Errorf("ListBySubscription = %d, want 3", len(bySub))
	}

	if err := m.Purge(ctx, scope.Scope{Subscription: "sub", ResourceGroup: "rg"}); err != nil {
		t.Fatalf("purge: %v", err)
	}

	bySub, _ = m.ListBySubscription(ctx, "sub")
	if len(bySub) != 1 {
		t.Errorf("after purge ListBySubscription = %d, want 1", len(bySub))
	}
}

func TestSnapshotRestore(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	created := createStd(t, m)

	data, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	restored := newMock()
	if err := restored.Restore(ctx, data); err != nil {
		t.Fatalf("restore: %v", err)
	}

	got, err := restored.Get(ctx, "sub", "rg", "pv1")
	if err != nil {
		t.Fatalf("get after restore: %v", err)
	}

	if got.Endpoints.Catalog != created.Endpoints.Catalog ||
		got.ManagedResources.StorageAccount != created.ManagedResources.StorageAccount ||
		got.Identity.PrincipalID != created.Identity.PrincipalID {
		t.Errorf("restore lost stable fields: %+v", got)
	}
}

func TestValidation(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	if _, _, err := m.CreateOrUpdate(ctx, "", "rg", "n", "eastus", &driver.Input{}); !cerrors.IsInvalidArgument(err) {
		t.Errorf("empty sub err = %v, want InvalidArgument", err)
	}
}

func TestListOperations(t *testing.T) {
	m := newMock()

	ops, err := m.ListOperations(context.Background())
	if err != nil {
		t.Fatalf("ListOperations: %v", err)
	}

	if len(ops) == 0 {
		t.Fatal("expected non-empty operations catalog")
	}

	seen := make(map[string]bool, len(ops))
	for i, op := range ops {
		if !strings.HasPrefix(op.Name, "Microsoft.Purview/") {
			t.Errorf("op[%d].Name = %q, want Microsoft.Purview/ prefix", i, op.Name)
		}

		if op.Provider != "Microsoft.Purview" || op.Resource == "" || op.Operation == "" || op.Description == "" {
			t.Errorf("op[%d] incomplete display metadata: %+v", i, op)
		}

		seen[op.Name] = true
	}

	if !seen["Microsoft.Purview/checknameavailability/read"] {
		t.Error("operations catalog missing Microsoft.Purview/checknameavailability/read")
	}

	if seen["Microsoft.Purview/checkNameAvailability/action"] {
		t.Error("operations catalog should not include invalid Microsoft.Purview/checkNameAvailability/action")
	}

	origName := ops[0].Name
	ops[0].Name = "mutated"

	again, err := m.ListOperations(context.Background())
	if err != nil {
		t.Fatalf("ListOperations second call: %v", err)
	}

	if again[0].Name != origName {
		t.Errorf("catalog mutated via returned slice: got %q, want %q", again[0].Name, origName)
	}
}
