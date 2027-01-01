package datafactory

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/datafactory/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func TestLinkedServiceCRUDAndValidation(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	// All operations require the parent factory to exist.
	if _, err := m.CreateOrUpdateLinkedService(ctx, driver.LinkedServiceConfig{
		ResourceGroup: "rg1", FactoryName: "missing", Name: "ls1",
		Properties: map[string]any{"type": "AzureBlobStorage"},
	}); !cerrors.IsNotFound(err) {
		t.Fatalf("create under missing factory: got %v, want NotFound", err)
	}

	if _, _, err := m.GetLinkedService(ctx, "rg1", "missing", "ls1", ""); !cerrors.IsNotFound(err) {
		t.Fatalf("get under missing factory: got %v, want NotFound", err)
	}

	if _, err := m.DeleteLinkedService(ctx, "rg1", "missing", "ls1"); !cerrors.IsNotFound(err) {
		t.Fatalf("delete under missing factory: got %v, want NotFound", err)
	}

	if _, err := m.ListLinkedServicesByFactory(ctx, "rg1", "missing"); !cerrors.IsNotFound(err) {
		t.Fatalf("list under missing factory: got %v, want NotFound", err)
	}

	mustCreate(t, m, driver.FactoryConfig{Name: "adf1", ResourceGroup: "rg1", Location: "eastus"})

	// Validation: bad names and missing properties.type.
	for _, bad := range []string{"", "-bad", "bad<name", "bad/name", "bad?name", strings.Repeat("a", 261)} {
		if _, err := m.CreateOrUpdateLinkedService(ctx, driver.LinkedServiceConfig{
			ResourceGroup: "rg1", FactoryName: "adf1", Name: bad,
			Properties: map[string]any{"type": "AzureBlobStorage"},
		}); !cerrors.IsInvalidArgument(err) {
			t.Errorf("bad name %q: got %v, want InvalidArgument", bad, err)
		}
	}

	for _, props := range []map[string]any{nil, {}, {"type": ""}, {"type": 123}} {
		if _, err := m.CreateOrUpdateLinkedService(ctx, driver.LinkedServiceConfig{
			ResourceGroup: "rg1", FactoryName: "adf1", Name: "ls_valid", Properties: props,
		}); !cerrors.IsInvalidArgument(err) {
			t.Errorf("bad props %v: got %v, want InvalidArgument", props, err)
		}
	}

	inProps := map[string]any{
		"type":           "AzureBlobStorage",
		"typeProperties": map[string]any{"connectionString": "DefaultEndpointsProtocol=https;..."},
	}

	created, err := m.CreateOrUpdateLinkedService(ctx, driver.LinkedServiceConfig{
		ResourceGroup: "rg1", FactoryName: "adf1", Name: "ls_1", Properties: inProps,
	})
	if err != nil {
		t.Fatalf("CreateOrUpdateLinkedService: %v", err)
	}

	if created.ETag == "" || !strings.HasSuffix(created.ID, "/factories/adf1/linkedservices/ls_1") {
		t.Fatalf("unexpected created linked service: %+v", created)
	}

	// Defensive copy check on input and returned maps.
	inProps["type"] = "mutated"
	created.Properties["type"] = "caller-mutated"

	got, notMod, err := m.GetLinkedService(ctx, "rg1", "adf1", "ls_1", "")
	if err != nil || notMod {
		t.Fatalf("GetLinkedService: notMod=%v err=%v", notMod, err)
	}

	if got.Properties["type"] != "AzureBlobStorage" {
		t.Fatalf("store aliased properties map: %v", got.Properties)
	}

	// Update rotates ETag.
	updated, err := m.CreateOrUpdateLinkedService(ctx, driver.LinkedServiceConfig{
		ResourceGroup: "rg1", FactoryName: "adf1", Name: "ls_1",
		Properties: map[string]any{"type": "AzureSqlDatabase"},
	})
	if err != nil {
		t.Fatalf("update linked service: %v", err)
	}

	if updated.ETag == "" || updated.ETag == created.ETag {
		t.Fatalf("ETag did not advance on update: %q -> %q", created.ETag, updated.ETag)
	}

	// List returns sorted results.
	_, err = m.CreateOrUpdateLinkedService(ctx, driver.LinkedServiceConfig{
		ResourceGroup: "rg1", FactoryName: "adf1", Name: "aaa",
		Properties: map[string]any{"type": "AzureBlobStorage"},
	})
	if err != nil {
		t.Fatalf("create second linked service: %v", err)
	}

	list, err := m.ListLinkedServicesByFactory(ctx, "rg1", "adf1")
	if err != nil || len(list) != 2 || list[0].Name != "aaa" || list[1].Name != "ls_1" {
		t.Fatalf("unexpected list: %+v err=%v", list, err)
	}

	// Delete existing returns true, absent returns false (no error).
	existed, err := m.DeleteLinkedService(ctx, "rg1", "adf1", "aaa")
	if err != nil || !existed {
		t.Fatalf("delete existing: existed=%v err=%v", existed, err)
	}

	existed, err = m.DeleteLinkedService(ctx, "rg1", "adf1", "aaa")
	if err != nil || existed {
		t.Fatalf("delete absent: existed=%v err=%v, want false/nil", existed, err)
	}
}

func TestLinkedServiceETagPreconditions(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	mustCreate(t, m, driver.FactoryConfig{Name: "adf1", ResourceGroup: "rg1", Location: "eastus"})

	// If-Match on missing linked service returns Aborted.
	if _, err := m.CreateOrUpdateLinkedService(ctx, driver.LinkedServiceConfig{
		ResourceGroup: "rg1", FactoryName: "adf1", Name: "ls1", IfMatch: "*",
		Properties: map[string]any{"type": "AzureBlobStorage"},
	}); cerrors.GetCode(err) != cerrors.Aborted {
		t.Fatalf("If-Match * on missing: got %v, want Aborted", err)
	}

	ls, err := m.CreateOrUpdateLinkedService(ctx, driver.LinkedServiceConfig{
		ResourceGroup: "rg1", FactoryName: "adf1", Name: "ls1",
		Properties: map[string]any{"type": "AzureBlobStorage"},
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	// Weak ETag and stale ETag fail on If-Match.
	for _, bad := range []string{`"stale"`, "W/" + ls.ETag, "w/" + ls.ETag} {
		if _, err := m.CreateOrUpdateLinkedService(ctx, driver.LinkedServiceConfig{
			ResourceGroup: "rg1", FactoryName: "adf1", Name: "ls1", IfMatch: bad,
			Properties: map[string]any{"type": "AzureSqlDatabase"},
		}); cerrors.GetCode(err) != cerrors.Aborted {
			t.Fatalf("If-Match %s: got %v, want Aborted", bad, err)
		}
	}

	// Comma-separated If-Match list containing stored tag succeeds.
	ls2, err := m.CreateOrUpdateLinkedService(ctx, driver.LinkedServiceConfig{
		ResourceGroup: "rg1", FactoryName: "adf1", Name: "ls1", IfMatch: `"other", ` + ls.ETag,
		Properties: map[string]any{"type": "AzureSqlDatabase"},
	})
	if err != nil || ls2.ETag == ls.ETag {
		t.Fatalf("If-Match list update failed: ls2=%+v err=%v", ls2, err)
	}

	// If-None-Match uses weak comparison (RFC 9110 §13.1.2).
	for _, match := range []string{ls2.ETag, "W/" + ls2.ETag, "w/" + ls2.ETag, "*", `"other", ` + ls2.ETag} {
		_, notMod, err := m.GetLinkedService(ctx, "rg1", "adf1", "ls1", match)
		if err != nil || !notMod {
			t.Errorf("If-None-Match %s: notMod=%v err=%v, want true/nil", match, notMod, err)
		}
	}

	_, notMod, err := m.GetLinkedService(ctx, "rg1", "adf1", "ls1", ls.ETag)
	if err != nil || notMod {
		t.Errorf("If-None-Match stale: notMod=%v err=%v, want false/nil", notMod, err)
	}
}

func TestLinkedServiceCascadeAndSnapshot(t *testing.T) {
	ctx := context.Background()
	fc := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(config.WithAccountID("sub-123"), config.WithClock(fc))
	m := New(opts)

	mustCreate(t, m, driver.FactoryConfig{Name: "adf1", ResourceGroup: "rg1", Location: "eastus"})
	first, err := m.CreateOrUpdateLinkedService(ctx, driver.LinkedServiceConfig{
		ResourceGroup: "rg1", FactoryName: "adf1", Name: "ls1",
		Properties: map[string]any{"type": "AzureBlobStorage"},
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	raw, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	restored := New(opts)
	if err := restored.Restore(ctx, raw); err != nil {
		t.Fatalf("restore: %v", err)
	}

	got, _, err := restored.GetLinkedService(ctx, "rg1", "adf1", "ls1", "")
	if err != nil || got.ETag != first.ETag {
		t.Fatalf("after restore: got=%+v err=%v want etag=%q", got, err, first.ETag)
	}

	// Delete and recreate after restore under unchanged clock must still advance ETag.
	if _, err := restored.DeleteLinkedService(ctx, "rg1", "adf1", "ls1"); err != nil {
		t.Fatalf("delete: %v", err)
	}

	recreated, err := restored.CreateOrUpdateLinkedService(ctx, driver.LinkedServiceConfig{
		ResourceGroup: "rg1", FactoryName: "adf1", Name: "ls1",
		Properties: map[string]any{"type": "AzureBlobStorage"},
	})
	if err != nil || recreated.ETag == first.ETag {
		t.Fatalf("recreated linked service reused ETag: first=%q recreated=%+v err=%v", first.ETag, recreated, err)
	}

	// DeleteFactory cascades linked services.
	if err := restored.DeleteFactory(ctx, "rg1", "adf1"); err != nil {
		t.Fatalf("DeleteFactory: %v", err)
	}

	mustCreate(t, restored, driver.FactoryConfig{Name: "adf1", ResourceGroup: "rg1", Location: "eastus"})

	list, err := restored.ListLinkedServicesByFactory(ctx, "rg1", "adf1")
	if err != nil || len(list) != 0 {
		t.Fatalf("expected empty linked services after factory delete/recreate, got %+v err=%v", list, err)
	}

	// RG Purge cascades linked services as well.
	if _, err := restored.CreateOrUpdateLinkedService(ctx, driver.LinkedServiceConfig{
		ResourceGroup: "rg1", FactoryName: "adf1", Name: "ls2",
		Properties: map[string]any{"type": "AzureBlobStorage"},
	}); err != nil {
		t.Fatalf("create ls2: %v", err)
	}

	if err := restored.Purge(ctx, scope.Scope{ResourceGroup: "rg1"}); err != nil {
		t.Fatalf("Purge: %v", err)
	}

	mustCreate(t, restored, driver.FactoryConfig{Name: "adf1", ResourceGroup: "rg1", Location: "eastus"})

	list, err = restored.ListLinkedServicesByFactory(ctx, "rg1", "adf1")
	if err != nil || len(list) != 0 {
		t.Fatalf("expected empty linked services after RG purge, got %+v err=%v", list, err)
	}
}
