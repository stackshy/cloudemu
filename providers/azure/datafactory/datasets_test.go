package datafactory

import (
	"context"
	"reflect"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/datafactory/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func datasetProps(typ, lsRef string) map[string]any {
	return map[string]any{
		"type": typ,
		"linkedServiceName": map[string]any{
			"type":          "LinkedServiceReference",
			"referenceName": lsRef,
		},
	}
}

func mustCreateLS(t *testing.T, m *Mock, rg, factory, name string) *driver.LinkedService {
	t.Helper()

	ls, err := m.CreateOrUpdateLinkedService(context.Background(), driver.LinkedServiceConfig{
		ResourceGroup: rg,
		FactoryName:   factory,
		Name:          name,
		Properties:    map[string]any{"type": "AzureBlobStorage"},
	})
	if err != nil {
		t.Fatalf("CreateOrUpdateLinkedService(%s): %v", name, err)
	}

	return ls
}

func TestDatasetCRUDAndValidation(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	mustCreate(t, m, driver.FactoryConfig{Name: "adf1", ResourceGroup: "rg1", Location: "eastus"})
	mustCreateLS(t, m, "rg1", "adf1", "ls1")

	dsA, err := m.CreateOrUpdateDataset(ctx, driver.DatasetConfig{
		ResourceGroup: "rg1",
		FactoryName:   "adf1",
		Name:          "ds-b",
		Properties:    datasetProps("DelimitedText", "ls1"),
	})
	if err != nil {
		t.Fatalf("create ds-b: %v", err)
	}

	if dsA.ETag == "" || !strings.HasPrefix(dsA.ETag, `"`) || !strings.HasSuffix(dsA.ETag, `"`) {
		t.Fatalf("expected quoted ETag, got %q", dsA.ETag)
	}

	if !strings.HasSuffix(dsA.ID, "/providers/Microsoft.DataFactory/factories/adf1/datasets/ds-b") {
		t.Fatalf("unexpected dataset ID: %q", dsA.ID)
	}

	if _, err := m.CreateOrUpdateDataset(ctx, driver.DatasetConfig{
		ResourceGroup: "rg1",
		FactoryName:   "adf1",
		Name:          "ds-a",
		Properties:    datasetProps("AzureSqlTable", "ls1"),
	}); err != nil {
		t.Fatalf("create ds-a: %v", err)
	}

	got, notMod, err := m.GetDataset(ctx, "rg1", "adf1", "ds-b", "")
	if err != nil || notMod {
		t.Fatalf("GetDataset: got=%+v notMod=%v err=%v", got, notMod, err)
	}

	if got.Name != "ds-b" || got.ETag != dsA.ETag {
		t.Fatalf("GetDataset mismatch: got=%+v wantETag=%q", got, dsA.ETag)
	}

	list, err := m.ListDatasetsByFactory(ctx, "rg1", "adf1")
	if err != nil {
		t.Fatalf("ListDatasetsByFactory: %v", err)
	}

	if len(list) != 2 || list[0].Name != "ds-a" || list[1].Name != "ds-b" {
		t.Fatalf("expected sorted [ds-a ds-b], got %+v", list)
	}

	existed, err := m.DeleteDataset(ctx, "rg1", "adf1", "ds-b")
	if err != nil || !existed {
		t.Fatalf("first DeleteDataset: existed=%v err=%v", existed, err)
	}

	existed, err = m.DeleteDataset(ctx, "rg1", "adf1", "ds-b")
	if err != nil || existed {
		t.Fatalf("second DeleteDataset: existed=%v err=%v", existed, err)
	}

	if _, _, err := m.GetDataset(ctx, "rg1", "adf1", "ds-b", ""); !cerrors.IsNotFound(err) {
		t.Fatalf("GetDataset after delete: got %v, want NotFound", err)
	}

	assertDatasetValidationFailures(t, m)
}

func assertDatasetValidationFailures(t *testing.T, m *Mock) {
	t.Helper()

	ctx := context.Background()

	cases := []struct {
		name      string
		cfg       driver.DatasetConfig
		wantCheck func(error) bool
	}{
		{"missing rg", driver.DatasetConfig{FactoryName: "adf1", Name: "d1", Properties: datasetProps("T", "ls1")}, cerrors.IsInvalidArgument},
		{"missing factory", driver.DatasetConfig{ResourceGroup: "rg1", Name: "d1", Properties: datasetProps("T", "ls1")}, cerrors.IsInvalidArgument},
		{"empty name", driver.DatasetConfig{ResourceGroup: "rg1", FactoryName: "adf1", Name: "", Properties: datasetProps("T", "ls1")}, cerrors.IsInvalidArgument},
		{"bad leading char", driver.DatasetConfig{ResourceGroup: "rg1", FactoryName: "adf1", Name: "-ds", Properties: datasetProps("T", "ls1")}, cerrors.IsInvalidArgument},
		{"disallowed char", driver.DatasetConfig{ResourceGroup: "rg1", FactoryName: "adf1", Name: "ds*1", Properties: datasetProps("T", "ls1")}, cerrors.IsInvalidArgument},
		{"too long", driver.DatasetConfig{ResourceGroup: "rg1", FactoryName: "adf1", Name: "a" + strings.Repeat("b", 260), Properties: datasetProps("T", "ls1")}, cerrors.IsInvalidArgument},
		{"261 runes", driver.DatasetConfig{ResourceGroup: "rg1", FactoryName: "adf1", Name: "a" + strings.Repeat("é", 260), Properties: datasetProps("T", "ls1")}, cerrors.IsInvalidArgument},
		{"nil properties", driver.DatasetConfig{ResourceGroup: "rg1", FactoryName: "adf1", Name: "d1"}, cerrors.IsInvalidArgument},
		{"missing type", driver.DatasetConfig{ResourceGroup: "rg1", FactoryName: "adf1", Name: "d1", Properties: map[string]any{"linkedServiceName": map[string]any{"type": "LinkedServiceReference", "referenceName": "ls1"}}}, cerrors.IsInvalidArgument},
		{"blank type", driver.DatasetConfig{ResourceGroup: "rg1", FactoryName: "adf1", Name: "d1", Properties: datasetProps("  ", "ls1")}, cerrors.IsInvalidArgument},
		{"missing linkedServiceName", driver.DatasetConfig{ResourceGroup: "rg1", FactoryName: "adf1", Name: "d1", Properties: map[string]any{"type": "DelimitedText"}}, cerrors.IsInvalidArgument},
		{"non-object linkedServiceName", driver.DatasetConfig{ResourceGroup: "rg1", FactoryName: "adf1", Name: "d1", Properties: map[string]any{"type": "DelimitedText", "linkedServiceName": "ls1"}}, cerrors.IsInvalidArgument},
		{"wrong ref type", driver.DatasetConfig{ResourceGroup: "rg1", FactoryName: "adf1", Name: "d1", Properties: map[string]any{"type": "DelimitedText", "linkedServiceName": map[string]any{"type": "DatasetReference", "referenceName": "ls1"}}}, cerrors.IsInvalidArgument},
		{"blank ref name", driver.DatasetConfig{ResourceGroup: "rg1", FactoryName: "adf1", Name: "d1", Properties: datasetProps("DelimitedText", " ")}, cerrors.IsInvalidArgument},
		{"missing factory record", driver.DatasetConfig{ResourceGroup: "rg1", FactoryName: "missing", Name: "d1", Properties: datasetProps("DelimitedText", "ls1")}, cerrors.IsNotFound},
		{"missing linked service", driver.DatasetConfig{ResourceGroup: "rg1", FactoryName: "adf1", Name: "d1", Properties: datasetProps("DelimitedText", "nope")}, cerrors.IsInvalidArgument},
	}

	for _, tc := range cases {
		if _, err := m.CreateOrUpdateDataset(ctx, tc.cfg); !tc.wantCheck(err) {
			t.Errorf("%s: unexpected error %v", tc.name, err)
		}
	}

	// Multibyte name of 260 runes is accepted.
	if _, err := m.CreateOrUpdateDataset(ctx, driver.DatasetConfig{
		ResourceGroup: "rg1",
		FactoryName:   "adf1",
		Name:          "a" + strings.Repeat("é", 259),
		Properties:    datasetProps("DelimitedText", "ls1"),
	}); err != nil {
		t.Fatalf("260-rune dataset name rejected: %v", err)
	}

	if _, _, err := m.GetDataset(ctx, "rg1", "missing", "d1", ""); !cerrors.IsNotFound(err) {
		t.Errorf("GetDataset missing factory: got %v, want NotFound", err)
	}

	if _, err := m.DeleteDataset(ctx, "rg1", "missing", "d1"); !cerrors.IsNotFound(err) {
		t.Errorf("DeleteDataset missing factory: got %v, want NotFound", err)
	}

	if _, err := m.ListDatasetsByFactory(ctx, "rg1", "missing"); !cerrors.IsNotFound(err) {
		t.Errorf("ListDatasetsByFactory missing factory: got %v, want NotFound", err)
	}
}

func TestDatasetReferenceIntegrityAndETags(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	mustCreate(t, m, driver.FactoryConfig{Name: "adf1", ResourceGroup: "rg1", Location: "eastus"})
	mustCreateLS(t, m, "rg1", "adf1", "ls1")
	mustCreateLS(t, m, "rg1", "adf1", "ls2")

	// If-Match on a missing dataset fails with Aborted.
	if _, err := m.CreateOrUpdateDataset(ctx, driver.DatasetConfig{
		ResourceGroup: "rg1", FactoryName: "adf1", Name: "ds1", IfMatch: "*",
		Properties: datasetProps("DelimitedText", "ls1"),
	}); err == nil || cerrors.GetCode(err) != cerrors.Aborted {
		t.Fatalf("If-Match on missing dataset: got %v, want Aborted", err)
	}

	ds1, err := m.CreateOrUpdateDataset(ctx, driver.DatasetConfig{
		ResourceGroup: "rg1", FactoryName: "adf1", Name: "ds1",
		Properties: map[string]any{
			"type":              "DelimitedText",
			"linkedServiceName": map[string]string{"type": "LinkedServiceReference", "referenceName": "LS1"},
		},
	})
	if err != nil {
		t.Fatalf("create ds1: %v", err)
	}

	// Deleting ls1 while referenced (case-insensitive) fails with FailedPrecondition.
	if _, err := m.DeleteLinkedService(ctx, "rg1", "adf1", "ls1"); err == nil || cerrors.GetCode(err) != cerrors.FailedPrecondition {
		t.Fatalf("DeleteLinkedService while referenced: got %v, want FailedPrecondition", err)
	}

	// Conditional checks: stale, weak, quoted comma list fail; exact, *, backslash list succeed.
	if _, err := m.CreateOrUpdateDataset(ctx, driver.DatasetConfig{
		ResourceGroup: "rg1", FactoryName: "adf1", Name: "ds1", IfMatch: `"stale"`,
		Properties: datasetProps("DelimitedText", "ls1"),
	}); err == nil || cerrors.GetCode(err) != cerrors.Aborted {
		t.Fatalf("stale If-Match: got %v, want Aborted", err)
	}

	if _, err := m.CreateOrUpdateDataset(ctx, driver.DatasetConfig{
		ResourceGroup: "rg1", FactoryName: "adf1", Name: "ds1", IfMatch: "W/" + ds1.ETag,
		Properties: datasetProps("DelimitedText", "ls1"),
	}); err == nil || cerrors.GetCode(err) != cerrors.Aborted {
		t.Fatalf("weak If-Match: got %v, want Aborted", err)
	}

	if _, err := m.CreateOrUpdateDataset(ctx, driver.DatasetConfig{
		ResourceGroup: "rg1", FactoryName: "adf1", Name: "ds1", IfMatch: `"a,*,b"`,
		Properties: datasetProps("DelimitedText", "ls1"),
	}); err == nil || cerrors.GetCode(err) != cerrors.Aborted {
		t.Fatalf("quoted comma If-Match: got %v, want Aborted", err)
	}

	// Repoint ds1 to ls2 using a backslash-containing entity-tag list.
	ds2, err := m.CreateOrUpdateDataset(ctx, driver.DatasetConfig{
		ResourceGroup: "rg1", FactoryName: "adf1", Name: "ds1", IfMatch: `"other\", ` + ds1.ETag,
		Properties: datasetProps("DelimitedText", "ls2"),
	})
	if err != nil {
		t.Fatalf("update ds1 with matching If-Match: %v", err)
	}

	if ds2.ETag == ds1.ETag {
		t.Fatalf("ETag did not advance on update: %q", ds2.ETag)
	}

	// Repointing unlocked deletion of ls1; ls2 remains locked.
	if existed, err := m.DeleteLinkedService(ctx, "rg1", "adf1", "ls1"); err != nil || !existed {
		t.Fatalf("DeleteLinkedService(ls1) after repoint: existed=%v err=%v", existed, err)
	}

	if _, err := m.DeleteLinkedService(ctx, "rg1", "adf1", "ls2"); err == nil || cerrors.GetCode(err) != cerrors.FailedPrecondition {
		t.Fatalf("DeleteLinkedService(ls2) while referenced: got %v, want FailedPrecondition", err)
	}

	// Weak If-None-Match checks on GET.
	for _, hdr := range []string{"*", ds2.ETag, "W/" + ds2.ETag, `"other", W/` + ds2.ETag} {
		_, notMod, err := m.GetDataset(ctx, "rg1", "adf1", "ds1", hdr)
		if err != nil || !notMod {
			t.Fatalf("GetDataset If-None-Match=%q: notMod=%v err=%v, want true", hdr, notMod, err)
		}
	}

	if _, notMod, err := m.GetDataset(ctx, "rg1", "adf1", "ds1", `"other"`); err != nil || notMod {
		t.Fatalf("GetDataset non-matching If-None-Match: notMod=%v err=%v, want false", notMod, err)
	}

	// Delete ds1, then ls2 can be deleted cleanly.
	if existed, err := m.DeleteDataset(ctx, "rg1", "adf1", "ds1"); err != nil || !existed {
		t.Fatalf("DeleteDataset(ds1): existed=%v err=%v", existed, err)
	}

	if existed, err := m.DeleteLinkedService(ctx, "rg1", "adf1", "ls2"); err != nil || !existed {
		t.Fatalf("DeleteLinkedService(ls2) after dataset delete: existed=%v err=%v", existed, err)
	}
}

func TestDatasetMaskingSnapshotAndCascade(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	mustCreate(t, m, driver.FactoryConfig{Name: "adf1", ResourceGroup: "rg1", Location: "eastus"})
	mustCreateLS(t, m, "rg1", "adf1", "ls1")

	typedSlice := []map[string]any{{"type": "SecureString", "value": "typed-slice-secret"}}
	typedMap := map[string]map[string]any{"db": {"type": "SecureString", "value": "typed-map-secret"}}
	strMap := map[string]string{"type": "SecureString", "value": "str-map-secret"}

	first, err := m.CreateOrUpdateDataset(ctx, driver.DatasetConfig{
		ResourceGroup: "rg1", FactoryName: "adf1", Name: "ds-sec",
		Properties: map[string]any{
			"type": "DelimitedText",
			"linkedServiceName": map[string]any{
				"type": "LinkedServiceReference", "referenceName": "ls1",
			},
			"typeProperties": map[string]any{
				"creds":         []any{map[string]any{"type": "SecureString", "value": "any-secret"}},
				"typedCreds":    typedSlice,
				"typedMapCreds": typedMap,
				"strSecret":     strMap,
			},
		},
	})
	if err != nil {
		t.Fatalf("create ds-sec: %v", err)
	}

	// Mutating caller inputs must not affect stored state.
	typedSlice[0]["value"] = "mutated"
	typedMap["db"]["value"] = "mutated"
	strMap["value"] = "mutated"

	got, _, err := m.GetDataset(ctx, "rg1", "adf1", "ds-sec", "")
	if err != nil {
		t.Fatalf("GetDataset: %v", err)
	}

	assertDatasetMasked(t, "Get", got.Properties)

	list, err := m.ListDatasetsByFactory(ctx, "rg1", "adf1")
	if err != nil || len(list) != 1 {
		t.Fatalf("ListDatasetsByFactory: len=%d err=%v", len(list), err)
	}

	assertDatasetMasked(t, "List", list[0].Properties)

	// Snapshot & restore round-trip preserves JSON-native state, unmasked secrets, refs, and ETag seq.
	if _, err := m.CreateOrUpdateDataset(ctx, driver.DatasetConfig{
		ResourceGroup: "rg1", FactoryName: "adf1", Name: "ds-snap",
		Properties: map[string]any{
			"type": "DelimitedText",
			"linkedServiceName": map[string]any{
				"type": "LinkedServiceReference", "referenceName": "ls1",
			},
			"typeProperties": map[string]any{
				"creds": []any{map[string]any{"type": "SecureString", "value": "snap-secret"}},
			},
		},
	}); err != nil {
		t.Fatalf("create ds-snap: %v", err)
	}

	rawBefore, _ := m.datasets.Get(datasetKey(m.opts.AccountID, "rg1", "adf1", "ds-snap"))

	snapData, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	restored := newMock()
	if err := restored.Restore(ctx, snapData); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	rawAfter, ok := restored.datasets.Get(datasetKey(m.opts.AccountID, "rg1", "adf1", "ds-snap"))
	if !ok || !reflect.DeepEqual(rawBefore, rawAfter) {
		t.Fatalf("dataset snapshot mismatch: ok=%v before=%+v after=%+v", ok, rawBefore, rawAfter)
	}

	// Reference protection persists after restore.
	if _, err := restored.DeleteLinkedService(ctx, "rg1", "adf1", "ls1"); err == nil || cerrors.GetCode(err) != cerrors.FailedPrecondition {
		t.Fatalf("post-restore DeleteLinkedService while referenced: got %v, want FailedPrecondition", err)
	}

	// Delete + recreate after restore must not reuse pre-snapshot ETag.
	if _, err := restored.DeleteDataset(ctx, "rg1", "adf1", "ds-sec"); err != nil {
		t.Fatalf("DeleteDataset after restore: %v", err)
	}

	recreated, err := restored.CreateOrUpdateDataset(ctx, driver.DatasetConfig{
		ResourceGroup: "rg1", FactoryName: "adf1", Name: "ds-sec",
		Properties: datasetProps("DelimitedText", "ls1"),
	})
	if err != nil || recreated.ETag == first.ETag {
		t.Fatalf("recreated dataset reused ETag: first=%q recreated=%+v err=%v", first.ETag, recreated, err)
	}

	// DeleteFactory cascades both datasets and linked services even when referenced.
	if err := restored.DeleteFactory(ctx, "rg1", "adf1"); err != nil {
		t.Fatalf("DeleteFactory: %v", err)
	}

	mustCreate(t, restored, driver.FactoryConfig{Name: "adf1", ResourceGroup: "rg1", Location: "eastus"})

	if dsList, err := restored.ListDatasetsByFactory(ctx, "rg1", "adf1"); err != nil || len(dsList) != 0 {
		t.Fatalf("expected empty datasets after DeleteFactory, got %+v err=%v", dsList, err)
	}

	if lsList, err := restored.ListLinkedServicesByFactory(ctx, "rg1", "adf1"); err != nil || len(lsList) != 0 {
		t.Fatalf("expected empty linked services after DeleteFactory, got %+v err=%v", lsList, err)
	}

	// RG Purge cascades both datasets and linked services.
	mustCreateLS(t, restored, "rg1", "adf1", "ls-purge")

	if _, err := restored.CreateOrUpdateDataset(ctx, driver.DatasetConfig{
		ResourceGroup: "rg1", FactoryName: "adf1", Name: "ds-purge",
		Properties: datasetProps("DelimitedText", "ls-purge"),
	}); err != nil {
		t.Fatalf("create ds-purge: %v", err)
	}

	if err := restored.Purge(ctx, scope.Scope{ResourceGroup: "rg1"}); err != nil {
		t.Fatalf("Purge: %v", err)
	}

	mustCreate(t, restored, driver.FactoryConfig{Name: "adf1", ResourceGroup: "rg1", Location: "eastus"})

	if dsList, err := restored.ListDatasetsByFactory(ctx, "rg1", "adf1"); err != nil || len(dsList) != 0 {
		t.Fatalf("expected empty datasets after RG Purge, got %+v err=%v", dsList, err)
	}

	if lsList, err := restored.ListLinkedServicesByFactory(ctx, "rg1", "adf1"); err != nil || len(lsList) != 0 {
		t.Fatalf("expected empty linked services after RG Purge, got %+v err=%v", lsList, err)
	}
}

func assertDatasetMasked(t *testing.T, op string, props map[string]any) {
	t.Helper()

	tp, _ := props["typeProperties"].(map[string]any)
	creds, _ := tp["creds"].([]any)
	c0, _ := creds[0].(map[string]any)
	if c0["value"] != secureStringMask {
		t.Fatalf("%s did not mask []any SecureString: %#v", op, c0)
	}

	typedCreds, _ := tp["typedCreds"].([]map[string]any)
	if len(typedCreds) != 1 || typedCreds[0]["value"] != secureStringMask {
		t.Fatalf("%s did not mask []map[string]any SecureString: %#v", op, typedCreds)
	}

	typedMapCreds, _ := tp["typedMapCreds"].(map[string]map[string]any)
	if typedMapCreds["db"]["value"] != secureStringMask {
		t.Fatalf("%s did not mask map[string]map[string]any SecureString: %#v", op, typedMapCreds)
	}

	strSecret, _ := tp["strSecret"].(map[string]string)
	if strSecret["value"] != secureStringMask {
		t.Fatalf("%s did not mask map[string]string SecureString: %#v", op, strSecret)
	}
}
