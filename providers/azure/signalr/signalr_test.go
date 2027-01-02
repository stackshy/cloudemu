package signalr_test

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/azure/signalr"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/signalr/driver"
)

func newMock() *signalr.Mock {
	return signalr.New(config.NewOptions())
}

func standardInput() *driver.Input {
	return &driver.Input{
		Location: "East US",
		Tags:     map[string]string{"env": "dev"},
		Sku:      &driver.Sku{Name: "Standard_S1", Capacity: 1},
		Identity: &driver.Identity{Type: "SystemAssigned"},
		Cors:     &driver.Cors{AllowedOrigins: []string{"https://example.com"}},
	}
}

func TestCreateComputesStableFields(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	created, isNew, err := m.CreateOrUpdate(ctx, "sub", "rg", "sig1", standardInput())
	if err != nil || !isNew {
		t.Fatalf("create: err=%v isNew=%v", err, isNew)
	}

	if created.ProvisioningState != "Succeeded" {
		t.Errorf("provisioningState = %q, want Succeeded", created.ProvisioningState)
	}

	if created.HostName != "sig1.service.signalr.net" {
		t.Errorf("hostName = %q, want sig1.service.signalr.net", created.HostName)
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

	if created.ServerlessTimeout != 30 {
		t.Errorf("serverlessTimeout = %d, want default 30", created.ServerlessTimeout)
	}
}

func TestGetIsStableAcrossReads(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	if _, _, err := m.CreateOrUpdate(ctx, "sub", "rg", "sig1", standardInput()); err != nil {
		t.Fatalf("create: %v", err)
	}

	a, err := m.Get(ctx, "sub", "rg", "sig1")
	if err != nil {
		t.Fatalf("get a: %v", err)
	}

	b, err := m.Get(ctx, "sub", "rg", "sig1")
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

	first, _, err := m.CreateOrUpdate(ctx, "sub", "rg", "sig1", standardInput())
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	in := standardInput()
	in.Sku = &driver.Sku{Name: "Standard_S1", Capacity: 5}
	in.Tags = map[string]string{"env": "prod"}

	updated, isNew, err := m.CreateOrUpdate(ctx, "sub", "rg", "sig1", in)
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

	if _, _, err := m.CreateOrUpdate(ctx, "sub", "rg", "sig1", standardInput()); err != nil {
		t.Fatalf("create: %v", err)
	}

	got, err := m.Get(ctx, "sub", "rg", "sig1")
	if err != nil {
		t.Fatalf("get: %v", err)
	}

	if got.Location != "East US" {
		t.Errorf("location = %q, want East US", got.Location)
	}
}

func TestCreateOrUpdateRejectsDifferentLocation(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	if _, _, err := m.CreateOrUpdate(ctx, "sub", "rg", "sig1", standardInput()); err != nil {
		t.Fatalf("create: %v", err)
	}

	// Updating with a different location is rejected and leaves the resource unchanged.
	moved := standardInput()
	moved.Location = "westus"
	moved.Tags = map[string]string{"env": "moved"}

	if _, _, err := m.CreateOrUpdate(ctx, "sub", "rg", "sig1", moved); !cerrors.IsFailedPrecondition(err) ||
		cerrors.ReasonOf(err) != driver.ReasonInvalidResourceLocation {
		t.Fatalf("different location: err = %v (reason=%q), want FailedPrecondition/%s",
			err, cerrors.ReasonOf(err), driver.ReasonInvalidResourceLocation)
	}

	got, err := m.Get(ctx, "sub", "rg", "sig1")
	if err != nil {
		t.Fatalf("get after rejected move: %v", err)
	}

	if got.Location != "East US" || got.Tags["env"] != "dev" {
		t.Errorf("rejected update modified resource: location=%q tags=%v", got.Location, got.Tags)
	}

	// Same location in another casing/spelling succeeds and preserves the stored spelling.
	sameCasing := standardInput()
	sameCasing.Location = "EASTUS"
	sameCasing.Tags = map[string]string{"env": "prod"}

	updated, isNew, err := m.CreateOrUpdate(ctx, "sub", "rg", "sig1", sameCasing)
	if err != nil || isNew {
		t.Fatalf("same location different casing: err=%v isNew=%v", err, isNew)
	}

	if updated.Location != "East US" {
		t.Errorf("location = %q, want stored spelling East US", updated.Location)
	}

	if updated.Tags["env"] != "prod" {
		t.Errorf("tags = %v, want env=prod", updated.Tags)
	}
}

func TestSkuTierDerivation(t *testing.T) {
	ctx := context.Background()

	cases := map[string]string{"Free_F1": "Free", "Standard_S1": "Standard", "Premium_P1": "Premium"}
	for name, wantTier := range cases {
		m := newMock()

		in := &driver.Input{Location: "East US", Sku: &driver.Sku{Name: name, Capacity: 1}}

		got, _, err := m.CreateOrUpdate(ctx, "sub", "rg", "sig-"+name, in)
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

	if _, _, err := m.CreateOrUpdate(ctx, "sub", "rg", "sig1", &driver.Input{}); !cerrors.IsInvalidArgument(err) {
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

	created, _, err := m.CreateOrUpdate(ctx, "sub", "rg", "sig1", standardInput())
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

	got, err := restored.Get(ctx, "sub", "rg", "sig1")
	if err != nil {
		t.Fatalf("get after restore: %v", err)
	}

	if got.HostName != created.HostName || got.PrimaryKey != created.PrimaryKey ||
		got.ExternalIP != created.ExternalIP {
		t.Errorf("computed fields not preserved across snapshot/restore")
	}
}

func TestRestart(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	if err := m.Restart(ctx, "sub", "rg", "sig1"); !cerrors.IsNotFound(err) {
		t.Errorf("restart missing: err = %v, want NotFound", err)
	}

	before, _, err := m.CreateOrUpdate(ctx, "sub", "rg", "sig1", standardInput())
	if err != nil {
		t.Fatal(err)
	}

	if err := m.Restart(ctx, "sub", "rg", "sig1"); err != nil {
		t.Fatalf("restart: %v", err)
	}

	after, err := m.Get(ctx, "sub", "rg", "sig1")
	if err != nil {
		t.Fatal(err)
	}

	if !reflect.DeepEqual(before, after) {
		t.Errorf("restart changed the resource:\n before: %+v\n after:  %+v", before, after)
	}

	if err := m.Restart(ctx, "sub", "other", "sig1"); !cerrors.IsNotFound(err) {
		t.Errorf("restart in another resource group: err = %v, want NotFound", err)
	}
}

func TestRegenerateKey(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	if _, err := m.RegenerateKey(ctx, "sub", "rg", "sig1", driver.KeyTypePrimary); !cerrors.IsNotFound(err) {
		t.Errorf("regenerate missing: err = %v, want NotFound", err)
	}

	last, _, err := m.CreateOrUpdate(ctx, "sub", "rg", "sig1", standardInput())
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		keyType            string
		primary, secondary bool // whether the key changes
	}{
		{driver.KeyTypePrimary, true, false},
		{"primary", true, false},
		{driver.KeyTypeSecondary, false, true},
		{driver.KeyTypeSalt, true, true},
	} {
		got, err := m.RegenerateKey(ctx, "sub", "rg", "sig1", tc.keyType)
		if err != nil {
			t.Fatalf("regenerate %s: %v", tc.keyType, err)
		}

		if (got.PrimaryKey != last.PrimaryKey) != tc.primary || (got.SecondaryKey != last.SecondaryKey) != tc.secondary {
			t.Errorf("regenerate %s: keys %q/%q -> %q/%q", tc.keyType,
				last.PrimaryKey, last.SecondaryKey, got.PrimaryKey, got.SecondaryKey)
		}

		if len(got.PrimaryKey) != len(last.PrimaryKey) || got.PrimaryKey == got.SecondaryKey {
			t.Errorf("regenerate %s: bad keys %q/%q", tc.keyType, got.PrimaryKey, got.SecondaryKey)
		}

		last = got
	}

	for _, keyType := range []string{"", "Bogus"} {
		if _, err := m.RegenerateKey(ctx, "sub", "rg", "sig1", keyType); !cerrors.IsInvalidArgument(err) {
			t.Errorf("keyType %q: err = %v, want InvalidArgument", keyType, err)
		}
	}

	// The new keys stay after an update and after a snapshot and restore.
	updated, _, err := m.CreateOrUpdate(ctx, "sub", "rg", "sig1", standardInput())
	if err != nil {
		t.Fatal(err)
	}

	data, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	restored := newMock()
	if err := restored.Restore(ctx, data); err != nil {
		t.Fatal(err)
	}

	got, err := restored.Get(ctx, "sub", "rg", "sig1")
	if err != nil {
		t.Fatal(err)
	}

	for what, s := range map[string]driver.SignalR{"update": updated, "restore": got} {
		if s.PrimaryKey != last.PrimaryKey || s.SecondaryKey != last.SecondaryKey {
			t.Errorf("keys changed by %s", what)
		}
	}
}
