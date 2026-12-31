package datafactory

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/datafactory/driver"
)

func newMock() *Mock {
	return New(config.NewOptions(config.WithAccountID("sub-123")))
}

func mustCreate(t *testing.T, m *Mock, cfg driver.FactoryConfig) *driver.Factory {
	t.Helper()

	f, created, err := m.CreateOrUpdateFactory(context.Background(), cfg)
	if err != nil {
		t.Fatalf("CreateOrUpdateFactory: %v", err)
	}

	if !created {
		t.Fatalf("expected created=true on first create")
	}

	return f
}

func TestCreateFactoryComputedFields(t *testing.T) {
	m := newMock()
	f := mustCreate(t, m, driver.FactoryConfig{
		Name:          "adf1",
		ResourceGroup: "rg1",
		Location:      "eastus",
	})

	if f.ProvisioningState != driver.StateSucceeded {
		t.Errorf("provisioningState = %q, want Succeeded", f.ProvisioningState)
	}

	if f.Version != driver.Version {
		t.Errorf("version = %q, want %q", f.Version, driver.Version)
	}

	if f.CreateTime == "" {
		t.Error("createTime not set")
	}

	if f.PublicNetworkAccess != driver.PublicNetworkAccessEnabled {
		t.Errorf("publicNetworkAccess = %q, want Enabled (default)", f.PublicNetworkAccess)
	}

	wantID := "/subscriptions/sub-123/resourceGroups/rg1/providers/Microsoft.DataFactory/factories/adf1"
	if f.ID != wantID {
		t.Errorf("id = %q, want %q", f.ID, wantID)
	}
}

func TestSystemAssignedIdentityStableAcrossGets(t *testing.T) {
	m := newMock()
	mustCreate(t, m, driver.FactoryConfig{
		Name:          "adf1",
		ResourceGroup: "rg1",
		Location:      "eastus",
		Identity:      &driver.ManagedIdentity{Type: "SystemAssigned"},
	})

	first, err := m.GetFactory(context.Background(), "rg1", "adf1")
	if err != nil {
		t.Fatalf("GetFactory: %v", err)
	}

	if first.Identity == nil || first.Identity.PrincipalID == "" || first.Identity.TenantID == "" {
		t.Fatalf("system-assigned identity missing principal/tenant: %+v", first.Identity)
	}

	// The prime drift suspects: principalId, tenantId and createTime must be
	// byte-identical across repeated reads.
	for i := 0; i < 5; i++ {
		got, err := m.GetFactory(context.Background(), "rg1", "adf1")
		if err != nil {
			t.Fatalf("GetFactory #%d: %v", i, err)
		}

		if got.Identity.PrincipalID != first.Identity.PrincipalID {
			t.Errorf("principalId drifted: %q != %q", got.Identity.PrincipalID, first.Identity.PrincipalID)
		}

		if got.Identity.TenantID != first.Identity.TenantID {
			t.Errorf("tenantId drifted: %q != %q", got.Identity.TenantID, first.Identity.TenantID)
		}

		if got.CreateTime != first.CreateTime {
			t.Errorf("createTime drifted: %q != %q", got.CreateTime, first.CreateTime)
		}
	}
}

func TestPrincipalIDDistinctPerResourceGroup(t *testing.T) {
	m := newMock()
	id := &driver.ManagedIdentity{Type: "SystemAssigned"}

	a := mustCreate(t, m, driver.FactoryConfig{Name: "adf", ResourceGroup: "rgA", Location: "eastus", Identity: id})
	b := mustCreate(t, m, driver.FactoryConfig{Name: "adf", ResourceGroup: "rgB", Location: "eastus", Identity: id})

	if a.Identity.PrincipalID == b.Identity.PrincipalID {
		t.Error("same-named factories in different resource groups share a principalId")
	}
}

func TestNoneIdentityResolvesNil(t *testing.T) {
	m := newMock()
	f := mustCreate(t, m, driver.FactoryConfig{
		Name:          "adf1",
		ResourceGroup: "rg1",
		Location:      "eastus",
		Identity:      &driver.ManagedIdentity{Type: "None"},
	})

	if f.Identity != nil {
		t.Errorf("None identity should resolve to nil, got %+v", f.Identity)
	}
}

func TestUpdatePreservesCreateTimeAndID(t *testing.T) {
	m := newMock()
	first := mustCreate(t, m, driver.FactoryConfig{Name: "adf1", ResourceGroup: "rg1", Location: "eastus"})

	updated, created, err := m.CreateOrUpdateFactory(context.Background(), driver.FactoryConfig{
		Name:                "adf1",
		ResourceGroup:       "rg1",
		Location:            "eastus",
		Tags:                map[string]string{"env": "prod"},
		PublicNetworkAccess: driver.PublicNetworkAccessDisabled,
	})
	if err != nil {
		t.Fatalf("update: %v", err)
	}

	if created {
		t.Error("expected created=false on update")
	}

	if updated.CreateTime != first.CreateTime {
		t.Errorf("createTime changed on update: %q != %q", updated.CreateTime, first.CreateTime)
	}

	if updated.ID != first.ID {
		t.Errorf("id changed on update: %q != %q", updated.ID, first.ID)
	}

	if updated.PublicNetworkAccess != driver.PublicNetworkAccessDisabled {
		t.Errorf("publicNetworkAccess = %q, want Disabled", updated.PublicNetworkAccess)
	}
}

func TestPatchReplacesTags(t *testing.T) {
	m := newMock()
	mustCreate(t, m, driver.FactoryConfig{
		Name:          "adf1",
		ResourceGroup: "rg1",
		Location:      "eastus",
		Tags:          map[string]string{"a": "1", "b": "2"},
	})

	got, err := m.UpdateFactory(context.Background(), "rg1", "adf1", map[string]string{"c": "3"}, nil)
	if err != nil {
		t.Fatalf("UpdateFactory: %v", err)
	}

	if len(got.Tags) != 1 || got.Tags["c"] != "3" {
		t.Errorf("PATCH should REPLACE tags, got %+v", got.Tags)
	}
}

func TestPatchAddsIdentity(t *testing.T) {
	m := newMock()
	mustCreate(t, m, driver.FactoryConfig{Name: "adf1", ResourceGroup: "rg1", Location: "eastus"})

	got, err := m.UpdateFactory(
		context.Background(), "rg1", "adf1", nil, &driver.ManagedIdentity{Type: "SystemAssigned"},
	)
	if err != nil {
		t.Fatalf("UpdateFactory: %v", err)
	}

	if got.Identity == nil || got.Identity.PrincipalID == "" {
		t.Errorf("PATCH identity not applied: %+v", got.Identity)
	}
}

func TestGlobalParametersRoundTrip(t *testing.T) {
	m := newMock()
	mustCreate(t, m, driver.FactoryConfig{
		Name:          "adf1",
		ResourceGroup: "rg1",
		Location:      "eastus",
		GlobalParameters: map[string]driver.GlobalParameterSpec{
			"region": {Type: "String", Value: "east"},
		},
	})

	got, err := m.GetFactory(context.Background(), "rg1", "adf1")
	if err != nil {
		t.Fatalf("GetFactory: %v", err)
	}

	gp, ok := got.GlobalParameters["region"]
	if !ok || gp.Type != "String" || gp.Value != "east" {
		t.Errorf("globalParameters round-trip failed: %+v", got.GlobalParameters)
	}
}

func TestListDeterministicAndScoped(t *testing.T) {
	m := newMock()
	mustCreate(t, m, driver.FactoryConfig{Name: "adf-z", ResourceGroup: "rg1", Location: "eastus"})
	mustCreate(t, m, driver.FactoryConfig{Name: "adf-a", ResourceGroup: "rg1", Location: "eastus"})
	mustCreate(t, m, driver.FactoryConfig{Name: "adf-m", ResourceGroup: "rg2", Location: "eastus"})

	all, err := m.ListFactories(context.Background())
	if err != nil {
		t.Fatalf("ListFactories: %v", err)
	}

	if len(all) != 3 {
		t.Fatalf("ListFactories len = %d, want 3", len(all))
	}

	// Ordered by ID (deterministic: no list drift).
	for i := 1; i < len(all); i++ {
		if all[i-1].ID > all[i].ID {
			t.Errorf("ListFactories not sorted by ID: %q > %q", all[i-1].ID, all[i].ID)
		}
	}

	byRG, err := m.ListFactoriesByResourceGroup(context.Background(), "rg1")
	if err != nil {
		t.Fatalf("ListFactoriesByResourceGroup: %v", err)
	}

	if len(byRG) != 2 {
		t.Errorf("rg1 list len = %d, want 2", len(byRG))
	}
}

func TestDeleteFactory(t *testing.T) {
	m := newMock()
	mustCreate(t, m, driver.FactoryConfig{Name: "adf1", ResourceGroup: "rg1", Location: "eastus"})

	if err := m.DeleteFactory(context.Background(), "rg1", "adf1"); err != nil {
		t.Fatalf("DeleteFactory: %v", err)
	}

	if _, err := m.GetFactory(context.Background(), "rg1", "adf1"); err == nil {
		t.Error("expected NotFound after delete")
	}

	if err := m.DeleteFactory(context.Background(), "rg1", "adf1"); err == nil {
		t.Error("expected NotFound deleting missing factory")
	}
}

func TestCreateValidation(t *testing.T) {
	m := newMock()

	if _, _, err := m.CreateOrUpdateFactory(context.Background(), driver.FactoryConfig{ResourceGroup: "rg1"}); err == nil {
		t.Error("expected error for missing name")
	}

	if _, _, err := m.CreateOrUpdateFactory(context.Background(), driver.FactoryConfig{Name: "adf1"}); err == nil {
		t.Error("expected error for missing resource group")
	}

	for _, badName := range []string{"ab", "-adf1", "adf1-", "adf--1", "adf_1"} {
		_, _, err := m.CreateOrUpdateFactory(context.Background(), driver.FactoryConfig{
			Name: badName, ResourceGroup: "rg1", Location: "eastus",
		})
		if !cerrors.IsInvalidArgument(err) {
			t.Errorf("bad name %q: got err %v, want InvalidArgument", badName, err)
		}
	}

	if _, _, err := m.CreateOrUpdateFactory(context.Background(), driver.FactoryConfig{
		Name: "adf1", ResourceGroup: "rg1", Location: "eastus", PublicNetworkAccess: "Maybe",
	}); !cerrors.IsInvalidArgument(err) {
		t.Errorf("bad publicNetworkAccess: got err %v, want InvalidArgument", err)
	}

	if _, _, err := m.CreateOrUpdateFactory(context.Background(), driver.FactoryConfig{
		Name: "adf1", ResourceGroup: "rg1", Location: "eastus", Identity: &driver.ManagedIdentity{Type: "Bogus"},
	}); !cerrors.IsInvalidArgument(err) {
		t.Errorf("bad identity type: got err %v, want InvalidArgument", err)
	}

	mustCreate(t, m, driver.FactoryConfig{Name: "adf1", ResourceGroup: "rg1", Location: "East US"})

	// Equivalent region spelling must be accepted.
	if _, _, err := m.CreateOrUpdateFactory(context.Background(), driver.FactoryConfig{
		Name: "adf1", ResourceGroup: "rg1", Location: "eastus",
	}); err != nil {
		t.Errorf("normalized equivalent location should succeed, got %v", err)
	}

	// Omitted location on PUT must preserve the stored location.
	kept, _, err := m.CreateOrUpdateFactory(context.Background(), driver.FactoryConfig{
		Name: "adf1", ResourceGroup: "rg1",
	})
	if err != nil {
		t.Fatalf("PUT with empty location failed: %v", err)
	}

	if kept.Location != "eastus" {
		t.Errorf("PUT with empty location cleared location: got %q, want %q", kept.Location, "eastus")
	}

	// After an empty-location PUT, same normalized region still succeeds.
	if _, _, err := m.CreateOrUpdateFactory(context.Background(), driver.FactoryConfig{
		Name: "adf1", ResourceGroup: "rg1", Location: "East US",
	}); err != nil {
		t.Errorf("same location after empty-location PUT failed: %v", err)
	}

	if _, _, err := m.CreateOrUpdateFactory(context.Background(), driver.FactoryConfig{
		Name: "adf1", ResourceGroup: "rg1", Location: "westus",
	}); !cerrors.IsFailedPrecondition(err) {
		t.Errorf("location change: got err %v, want FailedPrecondition", err)
	}

	if _, err := m.UpdateFactory(context.Background(), "rg1", "adf1", nil, &driver.ManagedIdentity{Type: "Bogus"}); !cerrors.IsInvalidArgument(err) {
		t.Errorf("PATCH bad identity type: got err %v, want InvalidArgument", err)
	}
}

func TestReturnedCopyIsIsolated(t *testing.T) {
	m := newMock()
	tags := map[string]string{"a": "1"}
	f := mustCreate(t, m, driver.FactoryConfig{Name: "adf1", ResourceGroup: "rg1", Location: "eastus", Tags: tags})

	f.Tags["a"] = "mutated"
	tags["a"] = "caller-mutated"

	got, err := m.GetFactory(context.Background(), "rg1", "adf1")
	if err != nil {
		t.Fatalf("GetFactory: %v", err)
	}

	if got.Tags["a"] != "1" {
		t.Errorf("store aliased a caller/returned map: got %q", got.Tags["a"])
	}
}

func TestPatchPublicNetworkAccessAndIfMatchETag(t *testing.T) {
	ctx := context.Background()
	src := newMock()

	created := mustCreate(t, src, driver.FactoryConfig{
		Name: "adf-etag", ResourceGroup: "rg1", Location: "eastus",
	})
	if created.ETag == "" {
		t.Fatal("create must assign a non-empty ETag")
	}

	// PUT with If-Match on a missing factory must fail with Aborted.
	if _, _, err := src.CreateOrUpdateFactory(ctx, driver.FactoryConfig{
		Name: "adf-missing", ResourceGroup: "rg1", Location: "eastus", IfMatch: created.ETag,
	}); cerrors.GetCode(err) != cerrors.Aborted {
		t.Fatalf("PUT If-Match on missing factory: got %v, want Aborted", err)
	}

	// Stale If-Match on PATCH fails without mutating the factory.
	disabled := driver.PublicNetworkAccessDisabled
	if _, err := src.PatchFactory(ctx, "rg1", "adf-etag", driver.FactoryUpdate{
		PublicNetworkAccess: &disabled, IfMatch: `"stale"`,
	}); cerrors.GetCode(err) != cerrors.Aborted {
		t.Fatalf("PATCH stale If-Match: got %v, want Aborted", err)
	}

	if got, _ := src.GetFactory(ctx, "rg1", "adf-etag"); got.PublicNetworkAccess != driver.PublicNetworkAccessEnabled {
		t.Fatalf("stale PATCH mutated publicNetworkAccess to %q", got.PublicNetworkAccess)
	}

	// Invalid and empty publicNetworkAccess on PATCH are rejected.
	for _, bad := range []string{"", "Invalid"} {
		v := bad
		if _, err := src.PatchFactory(ctx, "rg1", "adf-etag", driver.FactoryUpdate{
			PublicNetworkAccess: &v,
		}); !cerrors.IsInvalidArgument(err) {
			t.Errorf("PATCH publicNetworkAccess=%q: got %v, want InvalidArgument", bad, err)
		}
	}

	// Matching If-Match updates publicNetworkAccess and advances ETag.
	patched, err := src.PatchFactory(ctx, "rg1", "adf-etag", driver.FactoryUpdate{
		PublicNetworkAccess: &disabled, IfMatch: created.ETag,
	})
	if err != nil {
		t.Fatalf("PATCH matching If-Match: %v", err)
	}

	if patched.PublicNetworkAccess != driver.PublicNetworkAccessDisabled {
		t.Fatalf("publicNetworkAccess = %q, want Disabled", patched.PublicNetworkAccess)
	}

	if patched.ETag == "" || patched.ETag == created.ETag {
		t.Fatalf("PATCH ETag did not advance: created=%q patched=%q", created.ETag, patched.ETag)
	}

	// Snapshot/restore preserves ETag and subsequent PUT with If-Match: * advances it.
	raw, err := snapshottest.Take(ctx, src, snapshot.Options{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	dst := newMock()
	if err := dst.Restore(ctx, raw); err != nil {
		t.Fatalf("restore: %v", err)
	}

	restored, err := dst.GetFactory(ctx, "rg1", "adf-etag")
	if err != nil || restored.ETag != patched.ETag {
		t.Fatalf("restored ETag mismatch: got %+v err=%v want %q", restored, err, patched.ETag)
	}

	// Stale PUT If-Match (using original create ETag) fails with Aborted.
	if _, _, err := dst.CreateOrUpdateFactory(ctx, driver.FactoryConfig{
		Name: "adf-etag", ResourceGroup: "rg1", Location: "eastus", IfMatch: created.ETag,
	}); cerrors.GetCode(err) != cerrors.Aborted {
		t.Fatalf("PUT stale If-Match: got %v, want Aborted", err)
	}

	updated, _, err := dst.CreateOrUpdateFactory(ctx, driver.FactoryConfig{
		Name: "adf-etag", ResourceGroup: "rg1", Location: "eastus", IfMatch: "*",
		PublicNetworkAccess: driver.PublicNetworkAccessEnabled,
	})
	if err != nil {
		t.Fatalf("PUT If-Match *: %v", err)
	}

	if updated.ETag == "" || updated.ETag == patched.ETag {
		t.Fatalf("PUT ETag did not advance: prev=%q updated=%q", patched.ETag, updated.ETag)
	}
}

func TestPatchMissingFactoryAndETagSequenceLifecycle(t *testing.T) {
	ctx := context.Background()
	fc := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(config.WithAccountID("sub-123"), config.WithClock(fc))
	m := New(opts)

	// Unconditional PATCH on a missing factory returns NotFound; conditional returns Aborted.
	if _, err := m.PatchFactory(ctx, "rg1", "missing", driver.FactoryUpdate{}); !cerrors.IsNotFound(err) {
		t.Fatalf("unconditional PATCH missing: got %v, want NotFound", err)
	}

	if _, err := m.PatchFactory(ctx, "rg1", "missing", driver.FactoryUpdate{IfMatch: `"any"`}); cerrors.GetCode(err) != cerrors.Aborted {
		t.Fatalf("conditional PATCH missing: got %v, want Aborted", err)
	}

	// Delete-and-recreate under unchanged FakeClock yields a distinct ETag.
	first := mustCreate(t, m, driver.FactoryConfig{Name: "adf-seq", ResourceGroup: "rg1", Location: "eastus"})

	if err := m.DeleteFactory(ctx, "rg1", "adf-seq"); err != nil {
		t.Fatalf("DeleteFactory: %v", err)
	}

	second := mustCreate(t, m, driver.FactoryConfig{Name: "adf-seq", ResourceGroup: "rg1", Location: "eastus"})
	if second.ETag == first.ETag {
		t.Fatalf("recreated factory reused ETag %q under unchanged clock", first.ETag)
	}

	// Snapshot/restore preserves etagSeq so a post-restore recreate still advances.
	raw, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	restoredMock := New(opts)
	if err := restoredMock.Restore(ctx, raw); err != nil {
		t.Fatalf("restore: %v", err)
	}

	if err := restoredMock.DeleteFactory(ctx, "rg1", "adf-seq"); err != nil {
		t.Fatalf("DeleteFactory after restore: %v", err)
	}

	third := mustCreate(t, restoredMock, driver.FactoryConfig{Name: "adf-seq", ResourceGroup: "rg1", Location: "eastus"})
	if third.ETag == second.ETag || third.ETag == first.ETag {
		t.Fatalf("post-restore recreated factory reused ETag: first=%q second=%q third=%q", first.ETag, second.ETag, third.ETag)
	}
}

func TestRestoreBackfillsLegacyEmptyETag(t *testing.T) {
	ctx := context.Background()
	legacyFactories, err := json.Marshal(map[string]driver.Factory{
		"rg1/adf-legacy": {
			Name: "adf-legacy", ResourceGroup: "rg1", Location: "eastus",
			CreateTime: "2026-01-01T00:00:00.0000000Z", ProvisioningState: driver.StateSucceeded,
			PublicNetworkAccess: driver.PublicNetworkAccessEnabled,
		},
	})
	if err != nil {
		t.Fatalf("marshal legacy factories: %v", err)
	}

	state, err := json.Marshal(dfSnapshot{Factories: legacyFactories})
	if err != nil {
		t.Fatalf("marshal legacy snapshot: %v", err)
	}

	m := newMock()
	if err := m.Restore(ctx, snapshot.Segment{State: state}); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	got, err := m.GetFactory(ctx, "rg1", "adf-legacy")
	if err != nil || got.ETag == "" {
		t.Fatalf("expected backfilled non-empty ETag, got %+v err=%v", got, err)
	}

	if _, err := m.PatchFactory(ctx, "rg1", "adf-legacy", driver.FactoryUpdate{IfMatch: `"wrong"`}); cerrors.GetCode(err) != cerrors.Aborted {
		t.Fatalf("PATCH wrong If-Match on backfilled ETag: got %v, want Aborted", err)
	}

	patched, err := m.PatchFactory(ctx, "rg1", "adf-legacy", driver.FactoryUpdate{IfMatch: got.ETag})
	if err != nil || patched.ETag == got.ETag {
		t.Fatalf("PATCH matching backfilled ETag failed: %+v err=%v", patched, err)
	}

	if _, _, err := m.CreateOrUpdateFactory(ctx, driver.FactoryConfig{
		Name: "adf-legacy", ResourceGroup: "rg1", Location: "eastus", IfMatch: got.ETag,
	}); cerrors.GetCode(err) != cerrors.Aborted {
		t.Fatalf("PUT stale If-Match after backfill: got %v, want Aborted", err)
	}

	if _, _, err := m.CreateOrUpdateFactory(ctx, driver.FactoryConfig{
		Name: "adf-legacy", ResourceGroup: "rg1", Location: "eastus", IfMatch: patched.ETag,
	}); err != nil {
		t.Fatalf("PUT matching ETag after backfill: %v", err)
	}
}

func TestIfMatchRejectsWeakETags(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	created := mustCreate(t, m, driver.FactoryConfig{
		Name: "adf-weak", ResourceGroup: "rg1", Location: "eastus",
		Tags: map[string]string{"env": "dev"}, PublicNetworkAccess: driver.PublicNetworkAccessEnabled,
	})

	disabled := driver.PublicNetworkAccessDisabled
	for _, weak := range []string{"W/" + created.ETag, "w/" + created.ETag} {
		if _, _, err := m.CreateOrUpdateFactory(ctx, driver.FactoryConfig{
			Name: "adf-weak", ResourceGroup: "rg1", Location: "eastus",
			Tags: map[string]string{"env": "prod"}, PublicNetworkAccess: disabled, IfMatch: weak,
		}); cerrors.GetCode(err) != cerrors.Aborted {
			t.Fatalf("PUT weak If-Match %s: got %v, want Aborted", weak, err)
		}

		if _, err := m.PatchFactory(ctx, "rg1", "adf-weak", driver.FactoryUpdate{
			Tags: map[string]string{"env": "prod"}, PublicNetworkAccess: &disabled, IfMatch: weak,
		}); cerrors.GetCode(err) != cerrors.Aborted {
			t.Fatalf("PATCH weak If-Match %s: got %v, want Aborted", weak, err)
		}
	}

	got, err := m.GetFactory(ctx, "rg1", "adf-weak")
	if err != nil {
		t.Fatalf("GetFactory: %v", err)
	}

	if got.ETag != created.ETag || got.PublicNetworkAccess != driver.PublicNetworkAccessEnabled || got.Tags["env"] != "dev" {
		t.Fatalf("weak If-Match modified factory: got %+v, want %+v", got, created)
	}
}
