package datafactory

import (
	"context"
	"reflect"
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
		Properties: map[string]any{
			"type": "AzureBlobStorage",
			"typeProperties": map[string]any{
				"serviceEndpoint":  "https://acct.blob.core.windows.net",
				"connectionString": map[string]any{"type": "SecureString", "value": "super-secret"},
			},
		},
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	before, _, err := m.GetLinkedService(ctx, "rg1", "adf1", "ls1", "")
	if err != nil {
		t.Fatalf("GetLinkedService before snapshot: %v", err)
	}

	if before.ETag != first.ETag || before.Properties["type"] != "AzureBlobStorage" {
		t.Fatalf("unexpected pre-snapshot read: %+v", before)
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
	if err != nil || !reflect.DeepEqual(got, before) {
		t.Fatalf("after restore mismatch:\ngot:  %+v\nwant: %+v\nerr:  %v", got, before, err)
	}

	// Verify the unmasked secret persisted in the store across snapshot/restore.
	stored, ok := restored.linkedServices.Get(linkedServiceKey(m.opts.AccountID, "rg1", "adf1", "ls1"))
	if !ok {
		t.Fatal("missing linked service in restored store")
	}

	storedTP, _ := stored.Properties["typeProperties"].(map[string]any)
	storedCS, _ := storedTP["connectionString"].(map[string]any)
	if storedCS["value"] != "super-secret" {
		t.Fatalf("restored store lost unmasked secret: got %#v", storedCS["value"])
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

func TestLinkedServiceSecureStringMaskingAndEdgeCases(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	mustCreate(t, m, driver.FactoryConfig{Name: "adf1", ResourceGroup: "rg1", Location: "eastus"})

	// Multibyte name of 260 runes is accepted; 261 runes is rejected.
	name260 := "a" + strings.Repeat("é", 259)
	if _, err := m.CreateOrUpdateLinkedService(ctx, driver.LinkedServiceConfig{
		ResourceGroup: "rg1", FactoryName: "adf1", Name: name260,
		Properties: map[string]any{"type": "AzureBlobStorage"},
	}); err != nil {
		t.Fatalf("260-rune name rejected: %v", err)
	}

	if _, err := m.CreateOrUpdateLinkedService(ctx, driver.LinkedServiceConfig{
		ResourceGroup: "rg1", FactoryName: "adf1", Name: "a" + strings.Repeat("é", 260),
		Properties: map[string]any{"type": "AzureBlobStorage"},
	}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("261-rune name: got %v, want InvalidArgument", err)
	}

	// SecureString values (top-level and nested inside objects/arrays) are masked
	// on Get and List while remaining intact in the store.
	typedMap := map[string]string{"k": "v1"}
	typedSlice := []string{"ann1"}

	if _, err := m.CreateOrUpdateLinkedService(ctx, driver.LinkedServiceConfig{
		ResourceGroup: "rg1", FactoryName: "adf1", Name: "ls-sec",
		Properties: map[string]any{
			"type":        "AzureBlobStorage",
			"annotations": typedSlice,
			"meta":        typedMap,
			"typeProperties": map[string]any{
				"connectionString": map[string]any{"type": "SecureString", "value": "top-secret"},
				"nested": map[string]any{
					"creds": []any{
						map[string]any{"type": "SecureString", "value": "nested-secret"},
					},
					"typedCreds": []map[string]any{
						{"type": "SecureString", "value": "typed-slice-secret"},
					},
					"typedMapCreds": map[string]map[string]any{
						"db": {"type": "SecureString", "value": "typed-map-secret"},
					},
				},
			},
		},
	}); err != nil {
		t.Fatalf("create ls-sec: %v", err)
	}

	// Mutating caller's typed map/slice must not affect stored state.
	typedMap["k"] = "mutated"
	typedSlice[0] = "mutated"

	got, _, err := m.GetLinkedService(ctx, "rg1", "adf1", "ls-sec", "")
	if err != nil {
		t.Fatalf("GetLinkedService: %v", err)
	}

	assertMaskedSecret(t, "Get", got.Properties)

	if mCopy, _ := got.Properties["meta"].(map[string]string); mCopy["k"] != "v1" {
		t.Fatalf("typed map aliased on create: %#v", got.Properties["meta"])
	} else {
		mCopy["k"] = "get-mutated"
	}

	if sCopy, _ := got.Properties["annotations"].([]string); len(sCopy) != 1 || sCopy[0] != "ann1" {
		t.Fatalf("typed slice aliased on create: %#v", got.Properties["annotations"])
	} else {
		sCopy[0] = "get-mutated"
	}

	list, err := m.ListLinkedServicesByFactory(ctx, "rg1", "adf1")
	if err != nil {
		t.Fatalf("ListLinkedServicesByFactory: %v", err)
	}

	found := false
	for i := range list {
		if list[i].Name != "ls-sec" {
			continue
		}

		found = true

		assertMaskedSecret(t, "List", list[i].Properties)

		if mCopy, _ := list[i].Properties["meta"].(map[string]string); mCopy["k"] != "v1" {
			t.Fatalf("typed map aliased on get: %#v", list[i].Properties["meta"])
		}

		if sCopy, _ := list[i].Properties["annotations"].([]string); sCopy[0] != "ann1" {
			t.Fatalf("typed slice aliased on get: %#v", list[i].Properties["annotations"])
		}
	}

	if !found {
		t.Fatal("ls-sec missing from list")
	}

	// Store must still hold the unmasked secret values.
	raw, ok := m.linkedServices.Get(linkedServiceKey(m.opts.AccountID, "rg1", "adf1", "ls-sec"))
	if !ok {
		t.Fatal("ls-sec missing from store")
	}

	tp := raw.Properties["typeProperties"].(map[string]any)
	if cs := tp["connectionString"].(map[string]any); cs["value"] != "top-secret" {
		t.Fatalf("store did not retain unmasked top-level secret: %#v", cs)
	}

	nested := tp["nested"].(map[string]any)
	creds := nested["creds"].([]any)
	if nc := creds[0].(map[string]any); nc["value"] != "nested-secret" {
		t.Fatalf("store did not retain unmasked nested secret: %#v", nc)
	}

	typedCreds := nested["typedCreds"].([]map[string]any)
	if typedCreds[0]["value"] != "typed-slice-secret" {
		t.Fatalf("store did not retain unmasked typed slice secret: %#v", typedCreds[0])
	}

	typedMapCreds := nested["typedMapCreds"].(map[string]map[string]any)
	if typedMapCreds["db"]["value"] != "typed-map-secret" {
		t.Fatalf("store did not retain unmasked typed map secret: %#v", typedMapCreds["db"])
	}

	// Quote-aware ETag header splitting: comma inside quotes must not act as wildcard.
	if etagMatchesStrong(`"current"`, `"a,*,b"`) {
		t.Fatal(`etagMatchesStrong matched "a,*,b" against "current"`)
	}

	if etagMatchesWeak(`"current"`, `"a,*,b"`) {
		t.Fatal(`etagMatchesWeak matched "a,*,b" against "current"`)
	}

	// Per RFC 9110 §8.8.3, backslash is not an escape character inside entity-tags.
	if !etagMatchesStrong(`"current"`, `"other\", "current"`) {
		t.Fatal(`etagMatchesStrong did not split RFC 9110 entity-tag list containing backslash`)
	}

	if !etagMatchesWeak(`"current"`, `"other\", "current"`) {
		t.Fatal(`etagMatchesWeak did not split RFC 9110 entity-tag list containing backslash`)
	}
}

func assertMaskedSecret(t *testing.T, op string, props map[string]any) {
	t.Helper()

	tp, _ := props["typeProperties"].(map[string]any)
	cs, _ := tp["connectionString"].(map[string]any)
	if cs["value"] != secureStringMask {
		t.Fatalf("%s did not mask connectionString: %#v", op, cs)
	}

	nested, _ := tp["nested"].(map[string]any)
	creds, _ := nested["creds"].([]any)
	nc, _ := creds[0].(map[string]any)
	if nc["value"] != secureStringMask {
		t.Fatalf("%s did not mask nested SecureString: %#v", op, nc)
	}

	typedCreds, _ := nested["typedCreds"].([]map[string]any)
	if len(typedCreds) != 1 || typedCreds[0]["value"] != secureStringMask {
		t.Fatalf("%s did not mask typed slice SecureString: %#v", op, typedCreds)
	}

	typedMapCreds, _ := nested["typedMapCreds"].(map[string]map[string]any)
	if typedMapCreds["db"]["value"] != secureStringMask {
		t.Fatalf("%s did not mask typed map SecureString: %#v", op, typedMapCreds)
	}
}
