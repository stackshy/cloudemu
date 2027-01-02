package webpubsub_test

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/azure/webpubsub"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/webpubsub/driver"
)

func newMock() *webpubsub.Mock {
	return webpubsub.New(config.NewOptions())
}

func standardInput() *driver.Input {
	return &driver.Input{
		Location: "East US",
		Tags:     map[string]string{"env": "dev"},
		Sku:      &driver.Sku{Name: "Standard_S1", Capacity: 1},
		Identity: &driver.Identity{Type: "SystemAssigned"},
		LiveTrace: &driver.LiveTrace{
			Enabled:    "true",
			Categories: []driver.LiveTraceCategory{{Name: "ConnectivityLogs", Enabled: "true"}},
		},
	}
}

func TestCreateComputesStableFields(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	created, isNew, err := m.CreateOrUpdate(ctx, "sub", "rg", "wps1", standardInput())
	if err != nil || !isNew {
		t.Fatalf("create: err=%v isNew=%v", err, isNew)
	}

	if created.ProvisioningState != "Succeeded" {
		t.Errorf("provisioningState = %q, want Succeeded", created.ProvisioningState)
	}

	if created.HostName != "wps1.webpubsub.azure.com" {
		t.Errorf("hostName = %q, want wps1.webpubsub.azure.com", created.HostName)
	}

	if created.PublicPort != 443 || created.ServerPort != 443 {
		t.Errorf("ports = %d/%d, want 443/443", created.PublicPort, created.ServerPort)
	}

	if created.ExternalIP == "" || !strings.HasPrefix(created.ExternalIP, "20.") {
		t.Errorf("externalIP = %q, want 20.x.x.x", created.ExternalIP)
	}

	if created.PrimaryKey == "" || created.SecondaryKey == "" || created.PrimaryKey == created.SecondaryKey {
		t.Errorf("keys = %q/%q, want distinct non-empty", created.PrimaryKey, created.SecondaryKey)
	}

	if created.Sku == nil || created.Sku.Tier != "Standard" || created.Sku.Size != "S1" {
		t.Errorf("sku tier/size derivation wrong: %+v", created.Sku)
	}

	if created.Identity == nil || created.Identity.PrincipalID == "" || created.Identity.TenantID == "" {
		t.Errorf("system identity ids not minted: %+v", created.Identity)
	}

	if created.Kind != "WebPubSub" {
		t.Errorf("kind = %q, want WebPubSub", created.Kind)
	}

	if created.Version != "1.0" {
		t.Errorf("version = %q, want 1.0", created.Version)
	}
}

func TestGetIsStableAcrossReads(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	if _, _, err := m.CreateOrUpdate(ctx, "sub", "rg", "wps1", standardInput()); err != nil {
		t.Fatalf("create: %v", err)
	}

	a, err := m.Get(ctx, "sub", "rg", "wps1")
	if err != nil {
		t.Fatalf("get a: %v", err)
	}

	b, err := m.Get(ctx, "sub", "rg", "wps1")
	if err != nil {
		t.Fatalf("get b: %v", err)
	}

	if a.HostName != b.HostName || a.ExternalIP != b.ExternalIP ||
		a.PrimaryKey != b.PrimaryKey || a.SecondaryKey != b.SecondaryKey ||
		a.PrimaryConnectionString() != b.PrimaryConnectionString() {
		t.Errorf("computed fields drifted between reads: %+v vs %+v", a, b)
	}
}

func TestUpdatePreservesComputedFields(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	first, _, err := m.CreateOrUpdate(ctx, "sub", "rg", "wps1", standardInput())
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	in := standardInput()
	in.Sku = &driver.Sku{Name: "Standard_S1", Capacity: 5}
	in.Tags = map[string]string{"env": "prod"}

	updated, isNew, err := m.CreateOrUpdate(ctx, "sub", "rg", "wps1", in)
	if err != nil || isNew {
		t.Fatalf("update: err=%v isNew=%v", err, isNew)
	}

	if updated.HostName != first.HostName || updated.ExternalIP != first.ExternalIP ||
		updated.PrimaryKey != first.PrimaryKey || updated.SecondaryKey != first.SecondaryKey {
		t.Errorf("computed fields changed on update")
	}

	if updated.Sku.Capacity != 5 {
		t.Errorf("capacity = %d, want 5", updated.Sku.Capacity)
	}

	if updated.Tags["env"] != "prod" {
		t.Errorf("tags not updated: %v", updated.Tags)
	}
}

func TestLocationImmutableIsPreservedByCaller(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	if _, _, err := m.CreateOrUpdate(ctx, "sub", "rg", "wps1", standardInput()); err != nil {
		t.Fatalf("create: %v", err)
	}

	got, err := m.Get(ctx, "sub", "rg", "wps1")
	if err != nil {
		t.Fatalf("get: %v", err)
	}

	if got.Location != "East US" {
		t.Errorf("location = %q, want East US", got.Location)
	}
}

func TestUpdateRejectsDifferentLocation(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	if _, _, err := m.CreateOrUpdate(ctx, "sub", "rg", "wps1", standardInput()); err != nil {
		t.Fatalf("create: %v", err)
	}

	in := standardInput()
	in.Location = "westus"
	in.Tags = map[string]string{"env": "moved"}

	_, _, err := m.CreateOrUpdate(ctx, "sub", "rg", "wps1", in)
	if !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("update with different location: err = %v, want FailedPrecondition", err)
	}

	if got := cerrors.ReasonOf(err); got != "InvalidResourceLocation" {
		t.Errorf("reason = %q, want InvalidResourceLocation", got)
	}

	stored, err := m.Get(ctx, "sub", "rg", "wps1")
	if err != nil {
		t.Fatalf("get after rejected update: %v", err)
	}

	if stored.Location != "East US" {
		t.Errorf("stored location = %q, want East US", stored.Location)
	}

	if stored.Tags["env"] != "dev" {
		t.Errorf("stored tags mutated on rejected update: %v", stored.Tags)
	}
}

func TestUpdateAllowsSameLocationDifferentCasing(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	if _, _, err := m.CreateOrUpdate(ctx, "sub", "rg", "wps1", standardInput()); err != nil {
		t.Fatalf("create: %v", err)
	}

	for _, loc := range []string{"eastus", "EASTUS", "east us"} {
		in := standardInput()
		in.Location = loc
		in.Tags = map[string]string{"case": loc}

		updated, isNew, err := m.CreateOrUpdate(ctx, "sub", "rg", "wps1", in)
		if err != nil || isNew {
			t.Fatalf("update with location %q: err=%v isNew=%v", loc, err, isNew)
		}

		if updated.Location != "East US" {
			t.Errorf("location after %q = %q, want preserved East US", loc, updated.Location)
		}

		if updated.Tags["case"] != loc {
			t.Errorf("tags not updated for %q: %v", loc, updated.Tags)
		}
	}
}

func TestSkuTierDerivation(t *testing.T) {
	ctx := context.Background()

	cases := map[string]string{"Free_F1": "Free", "Standard_S1": "Standard", "Premium_P1": "Premium", "Premium_P2": "Premium"}
	for name, wantTier := range cases {
		m := newMock()

		in := &driver.Input{Location: "East US", Sku: &driver.Sku{Name: name, Capacity: 1}}

		got, _, err := m.CreateOrUpdate(ctx, "sub", "rg", "wps-"+name, in)
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}

		if got.Sku.Tier != wantTier {
			t.Errorf("sku %s tier = %q, want %q", name, got.Sku.Tier, wantTier)
		}
	}
}

func TestValidateRejectsMissingFields(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	if _, _, err := m.CreateOrUpdate(ctx, "sub", "rg", "wps1", &driver.Input{}); !cerrors.IsInvalidArgument(err) {
		t.Errorf("missing location: err = %v, want InvalidArgument", err)
	}
}

func TestGetNotFound(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	if _, err := m.Get(ctx, "sub", "rg", "nope"); !cerrors.IsNotFound(err) {
		t.Errorf("get missing: err = %v, want NotFound", err)
	}
}

func TestDeleteAndList(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	for _, n := range []string{"a", "b"} {
		if _, _, err := m.CreateOrUpdate(ctx, "sub", "rg", n, standardInput()); err != nil {
			t.Fatalf("create %s: %v", n, err)
		}
	}

	items, err := m.ListByResourceGroup(ctx, "sub", "rg")
	if err != nil || len(items) != 2 {
		t.Fatalf("list rg: err=%v n=%d", err, len(items))
	}

	existed, err := m.Delete(ctx, "sub", "rg", "a")
	if err != nil || !existed {
		t.Fatalf("delete a: err=%v existed=%v", err, existed)
	}

	again, err := m.Delete(ctx, "sub", "rg", "a")
	if err != nil || again {
		t.Fatalf("delete a again: err=%v existed=%v", err, again)
	}

	subItems, err := m.ListBySubscription(ctx, "sub")
	if err != nil || len(subItems) != 1 {
		t.Fatalf("list sub: err=%v n=%d", err, len(subItems))
	}
}

func TestPurgeResourceGroup(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	if _, _, err := m.CreateOrUpdate(ctx, "sub", "rg1", "a", standardInput()); err != nil {
		t.Fatalf("create: %v", err)
	}

	if _, _, err := m.CreateOrUpdate(ctx, "sub", "rg2", "b", standardInput()); err != nil {
		t.Fatalf("create: %v", err)
	}

	if err := m.Purge(ctx, scope.Scope{Subscription: "sub", ResourceGroup: "rg1"}); err != nil {
		t.Fatalf("purge: %v", err)
	}

	left, err := m.ListBySubscription(ctx, "sub")
	if err != nil || len(left) != 1 || left[0].ResourceGroup != "rg2" {
		t.Fatalf("after purge: err=%v items=%+v", err, left)
	}
}

func TestSnapshotRestoreRoundTrip(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	created, _, err := m.CreateOrUpdate(ctx, "sub", "rg", "wps1", standardInput())
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	data, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	restored := newMock()
	if err := restored.Restore(ctx, data); err != nil {
		t.Fatalf("restore: %v", err)
	}

	got, err := restored.Get(ctx, "sub", "rg", "wps1")
	if err != nil {
		t.Fatalf("get after restore: %v", err)
	}

	if got.HostName != created.HostName || got.PrimaryKey != created.PrimaryKey ||
		got.ExternalIP != created.ExternalIP {
		t.Errorf("computed fields not preserved across snapshot/restore")
	}
}

func TestDiscoverWebPubSub(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	if _, _, err := m.CreateOrUpdate(ctx, "sub", "rg", "wps1", standardInput()); err != nil {
		t.Fatalf("create: %v", err)
	}

	items, err := m.DiscoverWebPubSub(ctx)
	if err != nil || len(items) != 1 {
		t.Fatalf("discover: err=%v n=%d", err, len(items))
	}
}

func TestRestart(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	if err := m.Restart(ctx, "sub", "rg", "wps1"); !cerrors.IsNotFound(err) {
		t.Errorf("restart missing: err = %v, want NotFound", err)
	}

	before, _, err := m.CreateOrUpdate(ctx, "sub", "rg", "wps1", standardInput())
	if err != nil {
		t.Fatal(err)
	}

	if err := m.Restart(ctx, "sub", "rg", "wps1"); err != nil {
		t.Fatalf("restart: %v", err)
	}

	after, err := m.Get(ctx, "sub", "rg", "wps1")
	if err != nil {
		t.Fatal(err)
	}

	if !reflect.DeepEqual(before, after) {
		t.Errorf("restart changed the resource:\n before: %+v\n after:  %+v", before, after)
	}

	if err := m.Restart(ctx, "sub", "other", "wps1"); !cerrors.IsNotFound(err) {
		t.Errorf("restart in another resource group: err = %v, want NotFound", err)
	}
}

func TestRegenerateKey(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	created, _, err := m.CreateOrUpdate(ctx, "sub", "rg", "wps1", standardInput())
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	// Primary rotates only PrimaryKey and PrimaryConnectionString.
	afterPrimary, err := m.RegenerateKey(ctx, "sub", "rg", "wps1", driver.KeyTypePrimary)
	if err != nil {
		t.Fatalf("regenerate Primary: %v", err)
	}

	if afterPrimary.PrimaryKey == created.PrimaryKey {
		t.Errorf("PrimaryKey did not change after regenerating Primary")
	}

	if afterPrimary.SecondaryKey != created.SecondaryKey {
		t.Errorf("SecondaryKey changed after regenerating Primary")
	}

	if afterPrimary.PrimaryConnectionString() == created.PrimaryConnectionString() {
		t.Errorf("PrimaryConnectionString did not change after regenerating Primary")
	}

	// Secondary rotates only SecondaryKey.
	afterSecondary, err := m.RegenerateKey(ctx, "sub", "rg", "wps1", driver.KeyTypeSecondary)
	if err != nil {
		t.Fatalf("regenerate Secondary: %v", err)
	}

	if afterSecondary.PrimaryKey != afterPrimary.PrimaryKey {
		t.Errorf("PrimaryKey changed after regenerating Secondary")
	}

	if afterSecondary.SecondaryKey == afterPrimary.SecondaryKey {
		t.Errorf("SecondaryKey did not change after regenerating Secondary")
	}

	// Salt rotates both keys.
	afterSalt, err := m.RegenerateKey(ctx, "sub", "rg", "wps1", driver.KeyTypeSalt)
	if err != nil {
		t.Fatalf("regenerate Salt: %v", err)
	}

	if afterSalt.PrimaryKey == afterSecondary.PrimaryKey || afterSalt.SecondaryKey == afterSecondary.SecondaryKey {
		t.Errorf("Salt regeneration did not rotate both keys")
	}

	// Subsequent update (PUT) preserves rotated keys.
	in := standardInput()
	in.Tags = map[string]string{"env": "prod"}

	updated, _, err := m.CreateOrUpdate(ctx, "sub", "rg", "wps1", in)
	if err != nil {
		t.Fatalf("update: %v", err)
	}

	if updated.PrimaryKey != afterSalt.PrimaryKey || updated.SecondaryKey != afterSalt.SecondaryKey {
		t.Errorf("update reverted rotated keys")
	}

	// Snapshot/restore preserves rotated keys.
	data, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	restored := newMock()
	if err := restored.Restore(ctx, data); err != nil {
		t.Fatalf("restore: %v", err)
	}

	got, err := restored.Get(ctx, "sub", "rg", "wps1")
	if err != nil {
		t.Fatalf("get after restore: %v", err)
	}

	if got.PrimaryKey != afterSalt.PrimaryKey || got.SecondaryKey != afterSalt.SecondaryKey {
		t.Errorf("rotated keys not preserved across snapshot/restore")
	}

	// Invalid keyType returns InvalidArgument; missing resource returns NotFound.
	for _, bad := range []string{"", "Bogus"} {
		if _, err := m.RegenerateKey(ctx, "sub", "rg", "wps1", bad); !cerrors.IsInvalidArgument(err) {
			t.Errorf("keyType %q: err = %v, want InvalidArgument", bad, err)
		}
	}

	if _, err := m.RegenerateKey(ctx, "sub", "rg", "missing", driver.KeyTypePrimary); !cerrors.IsNotFound(err) {
		t.Errorf("missing resource: err = %v, want NotFound", err)
	}

	if _, err := m.RegenerateKey(ctx, "sub", "rg", "missing", "Bogus"); !cerrors.IsNotFound(err) {
		t.Errorf("missing resource with invalid keyType: err = %v, want NotFound", err)
	}
}
