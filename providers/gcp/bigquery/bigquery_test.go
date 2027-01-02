package bigquery

import (
	"context"
	"math"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/bigquery/driver"
)

const testProject = "proj-1"

func newMock(t *testing.T) *Mock {
	t.Helper()

	clock := config.NewFakeClock(time.Date(2024, 9, 5, 12, 0, 0, 0, time.UTC))

	return New(&config.Options{Clock: clock})
}

func requireNoError(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestInsertGetDataset(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	created, err := m.InsertDataset(ctx, testProject, &driver.Dataset{
		DatasetID:    "ds1",
		FriendlyName: "friendly",
		Labels:       map[string]string{"env": "test"},
	})
	requireNoError(t, err)

	if created.Location != defaultLocation {
		t.Fatalf("location = %q, want default %q", created.Location, defaultLocation)
	}

	if created.Etag == "" {
		t.Fatal("etag not set on create")
	}

	if created.CreationTime.IsZero() {
		t.Fatal("creationTime not set")
	}

	got, err := m.GetDataset(ctx, testProject, "ds1")
	requireNoError(t, err)

	if got.FriendlyName != "friendly" || got.Labels["env"] != "test" {
		t.Fatalf("round-trip mismatch: %+v", got)
	}
}

func TestTableSchemaValidation(t *testing.T) {
	baseFields := func() []driver.Field {
		return []driver.Field{
			{Name: "id", Type: "STRING", Mode: "REQUIRED"},
			{Name: "name", Type: "STRING", Mode: "NULLABLE"},
			{Name: "tags", Type: "STRING", Mode: "REPEATED"},
			{Name: "meta", Type: "RECORD", Mode: "NULLABLE", Fields: []driver.Field{
				{Name: "key", Type: "STRING", Mode: "NULLABLE"},
				{Name: "val", Type: "STRING", Mode: "NULLABLE"},
			}},
		}
	}
	setup := func(t *testing.T) (context.Context, *Mock) {
		t.Helper()

		ctx := context.Background()
		m := newMock(t)
		_, err := m.InsertDataset(ctx, testProject, &driver.Dataset{DatasetID: "ds1"})
		requireNoError(t, err)
		_, err = m.InsertTable(ctx, testProject, "ds1", &driver.Table{TableID: "t1", Schema: baseFields()})
		requireNoError(t, err)

		return ctx, m
	}

	t.Run("foreign_without_definition", func(t *testing.T) {
		ctx, m := setup(t)
		fields := append(baseFields(), driver.Field{Name: "external", Type: "FOREIGN"})
		_, err := m.InsertTable(ctx, testProject, "ds1", &driver.Table{TableID: "t2", Schema: fields})
		if !cerrors.IsInvalidArgument(err) {
			t.Fatalf("insert FOREIGN = %v, want InvalidArgument", err)
		}

		_, err = m.PatchTable(ctx, testProject, "ds1", "t1", &driver.TablePatch{SchemaSet: true, Schema: fields})
		if !cerrors.IsInvalidArgument(err) {
			t.Fatalf("append FOREIGN = %v, want InvalidArgument", err)
		}
	})

	t.Run("create_unknown_field_type", func(t *testing.T) {
		ctx := context.Background()
		m := newMock(t)
		_, err := m.InsertDataset(ctx, testProject, &driver.Dataset{DatasetID: "ds1"})
		requireNoError(t, err)

		schema := append(baseFields(), driver.Field{Name: "bad", Type: "BOGUS", Mode: "NULLABLE"})
		_, err = m.InsertTable(ctx, testProject, "ds1", &driver.Table{TableID: "t_bad", Schema: schema})
		if err == nil {
			t.Fatal("expected error for unknown field type on create, got nil")
		}
	})

	refused := []struct {
		name  string
		build func() []driver.Field
	}{
		{name: "missing_existing_column", build: func() []driver.Field {
			f := baseFields()

			return append(f[:1], f[2:]...)
		}},
		{name: "nested_missing_column", build: func() []driver.Field {
			f := baseFields()
			f[3].Fields = f[3].Fields[:1]

			return f
		}},
		{name: "nullable_to_required", build: func() []driver.Field {
			f := baseFields()
			f[1].Mode = "REQUIRED"

			return f
		}},
		{name: "nested_nullable_to_required", build: func() []driver.Field {
			f := baseFields()
			f[3].Fields[0].Mode = "REQUIRED"

			return f
		}},
		{name: "repeated_to_nullable", build: func() []driver.Field {
			f := baseFields()
			f[2].Mode = "NULLABLE"

			return f
		}},
		{name: "unknown_field_type", build: func() []driver.Field {
			return append(baseFields(), driver.Field{Name: "bad", Type: "BOGUS", Mode: "NULLABLE"})
		}},
		{name: "add_required_column", build: func() []driver.Field {
			return append(baseFields(), driver.Field{Name: "email", Type: "STRING", Mode: "REQUIRED"})
		}},
		{name: "change_column_type", build: func() []driver.Field {
			f := baseFields()
			f[1].Type = "INT64"

			return f
		}},
	}
	for _, tc := range refused {
		t.Run("patch_"+tc.name, func(t *testing.T) {
			ctx, m := setup(t)

			_, err := m.PatchTable(ctx, testProject, "ds1", "t1", &driver.TablePatch{SchemaSet: true, Schema: tc.build()})
			if err == nil {
				t.Fatalf("expected error on patch for %s, got nil", tc.name)
			}
		})
		t.Run("update_"+tc.name, func(t *testing.T) {
			ctx, m := setup(t)

			_, err := m.UpdateTable(ctx, testProject, "ds1", "t1", &driver.TablePatch{SchemaSet: true, Schema: tc.build()})
			if err == nil {
				t.Fatalf("expected error on update for %s, got nil", tc.name)
			}
		})
	}

	allowed := []struct {
		name  string
		build func() []driver.Field
	}{
		{name: "add_nullable_column", build: func() []driver.Field {
			return append(baseFields(), driver.Field{Name: "email", Type: "STRING", Mode: "NULLABLE"})
		}},
		{name: "relax_required_to_nullable", build: func() []driver.Field {
			f := baseFields()
			f[0].Mode = "NULLABLE"

			return f
		}},
	}
	for _, tc := range allowed {
		t.Run("patch_"+tc.name, func(t *testing.T) {
			ctx, m := setup(t)

			_, err := m.PatchTable(ctx, testProject, "ds1", "t1", &driver.TablePatch{SchemaSet: true, Schema: tc.build()})
			requireNoError(t, err)
		})
	}
}

func TestInsertDatasetDuplicate(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	_, err := m.InsertDataset(ctx, testProject, &driver.Dataset{DatasetID: "ds1"})
	requireNoError(t, err)

	_, err = m.InsertDataset(ctx, testProject, &driver.Dataset{DatasetID: "ds1"})
	if !cerrors.IsAlreadyExists(err) {
		t.Fatalf("want AlreadyExists, got %v", err)
	}
}

func TestGetDatasetNotFound(t *testing.T) {
	m := newMock(t)

	_, err := m.GetDataset(context.Background(), testProject, "missing")
	if !cerrors.IsNotFound(err) {
		t.Fatalf("want NotFound, got %v", err)
	}
}

func TestPatchDatasetMergesLabels(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	_, err := m.InsertDataset(ctx, testProject, &driver.Dataset{
		DatasetID: "ds1",
		Labels:    map[string]string{"a": "1", "b": "2"},
	})
	requireNoError(t, err)

	desc := "patched"
	patched, err := m.PatchDataset(ctx, testProject, "ds1", &driver.DatasetPatch{
		Description: &desc,
		Labels:      map[string]string{"b": "22", "c": "3"},
		LabelsSet:   true,
	})
	requireNoError(t, err)

	if patched.Description != "patched" {
		t.Fatalf("description = %q", patched.Description)
	}

	// Merge: a preserved, b overwritten, c added.
	want := map[string]string{"a": "1", "b": "22", "c": "3"}
	for k, v := range want {
		if patched.Labels[k] != v {
			t.Fatalf("label %s = %q, want %q (labels=%v)", k, patched.Labels[k], v, patched.Labels)
		}
	}
}

func TestUpdateDatasetReplacesLabels(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	_, err := m.InsertDataset(ctx, testProject, &driver.Dataset{
		DatasetID:    "ds1",
		FriendlyName: "orig",
		Labels:       map[string]string{"a": "1"},
	})
	requireNoError(t, err)

	// Replace: friendlyName omitted -> cleared; labels swapped.
	updated, err := m.UpdateDataset(ctx, testProject, "ds1", &driver.DatasetPatch{
		Labels:    map[string]string{"x": "9"},
		LabelsSet: true,
	})
	requireNoError(t, err)

	if updated.FriendlyName != "" {
		t.Fatalf("friendlyName not cleared on update: %q", updated.FriendlyName)
	}

	if _, ok := updated.Labels["a"]; ok {
		t.Fatalf("old label survived replace: %v", updated.Labels)
	}

	if updated.Labels["x"] != "9" {
		t.Fatalf("new label missing: %v", updated.Labels)
	}
}

func TestDatasetAccessPresence(t *testing.T) {
	m, ctx := newMock(t), t.Context()
	_, err := m.InsertDataset(ctx, testProject, &driver.Dataset{DatasetID: "ds1"})
	requireNoError(t, err)

	owners := []driver.AccessEntry{{Role: "OWNER", UserByEmail: "owner@example.com"}}
	readers := []driver.AccessEntry{{Role: "READER", SpecialGroup: "projectReaders"}}

	for _, tc := range []struct {
		name    string
		replace bool
		patch   driver.DatasetPatch
		want    []driver.AccessEntry
	}{
		{"update", true, driver.DatasetPatch{Access: []driver.AccessEntry{
			{Role: "roles/bigquery.dataOwner", UserByEmail: "owner@example.com"},
		}}, owners},
		{"patch", false, driver.DatasetPatch{Access: []driver.AccessEntry{
			{Role: "roles/bigquery.dataViewer", SpecialGroup: "projectReaders"},
		}}, readers},
		{"omitted", true, driver.DatasetPatch{}, readers},
		{"clear", false, driver.DatasetPatch{AccessSet: true}, nil},
	} {
		edit := m.PatchDataset
		if tc.replace {
			edit = m.UpdateDataset
		}

		_, err := edit(ctx, testProject, "ds1", &tc.patch)
		requireNoError(t, err)

		got, err := m.GetDataset(ctx, testProject, "ds1")
		requireNoError(t, err)

		if !reflect.DeepEqual(got.Access, tc.want) {
			t.Errorf("%s: access = %+v, want %+v", tc.name, got.Access, tc.want)
		}
	}
}

func TestPatchDatasetEtagPrecondition(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	_, err := m.InsertDataset(ctx, testProject, &driver.Dataset{DatasetID: "ds1"})
	requireNoError(t, err)

	for _, edit := range []func(context.Context, string, string, *driver.DatasetPatch) (*driver.Dataset, error){
		m.PatchDataset, m.UpdateDataset,
	} {
		_, err = edit(ctx, testProject, "ds1", &driver.DatasetPatch{Etag: "wrong"})
		requireConditionNotMet(t, err)

		ds, err := edit(ctx, testProject, "ds1", &driver.DatasetPatch{Etag: "*"})
		requireNoError(t, err)

		_, err = edit(ctx, testProject, "ds1", &driver.DatasetPatch{Etag: ds.Etag})
		requireNoError(t, err)

		_, err = edit(ctx, testProject, "ds1", &driver.DatasetPatch{Etag: ds.Etag})
		requireConditionNotMet(t, err)
	}

	_, err = m.InsertTable(ctx, testProject, "ds1", &driver.Table{TableID: "t"})
	requireNoError(t, err)

	for _, edit := range []func(context.Context, string, string, string, *driver.TablePatch) (*driver.Table, error){
		m.PatchTable, m.UpdateTable,
	} {
		_, err = edit(ctx, testProject, "ds1", "t", &driver.TablePatch{Etag: "wrong"})
		requireConditionNotMet(t, err)

		tbl, err := edit(ctx, testProject, "ds1", "t", &driver.TablePatch{Etag: "*"})
		requireNoError(t, err)

		_, err = edit(ctx, testProject, "ds1", "t", &driver.TablePatch{Etag: tbl.Etag})
		requireNoError(t, err)

		_, err = edit(ctx, testProject, "ds1", "t", &driver.TablePatch{Etag: tbl.Etag})
		requireConditionNotMet(t, err)
	}
}

func requireConditionNotMet(t *testing.T, err error) {
	t.Helper()

	if cerrors.GetCode(err) != cerrors.FailedPrecondition || cerrors.ReasonOf(err) != driver.ReasonConditionNotMet {
		t.Fatalf("stale etag: got %v (reason %q), want FailedPrecondition %q", err, cerrors.ReasonOf(err), driver.ReasonConditionNotMet)
	}
}

func TestDeleteDatasetContentsGuard(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	_, err := m.InsertDataset(ctx, testProject, &driver.Dataset{DatasetID: "ds1"})
	requireNoError(t, err)

	_, err = m.InsertTable(ctx, testProject, "ds1", &driver.Table{TableID: "t1"})
	requireNoError(t, err)

	// Non-empty without deleteContents is resourceInUse.
	if err := m.DeleteDataset(ctx, testProject, "ds1", false); cerrors.ReasonOf(err) != driver.ReasonDatasetInUse {
		t.Fatalf("want %s, got %v", driver.ReasonDatasetInUse, err)
	}

	// deleteContents=true succeeds.
	requireNoError(t, m.DeleteDataset(ctx, testProject, "ds1", true))

	if _, err := m.GetDataset(ctx, testProject, "ds1"); !cerrors.IsNotFound(err) {
		t.Fatalf("dataset still present after delete: %v", err)
	}
}

func TestListDatasetsOrdered(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	for _, id := range []string{"c", "a", "b"} {
		_, err := m.InsertDataset(ctx, testProject, &driver.Dataset{DatasetID: id})
		requireNoError(t, err)
	}

	got, err := m.ListDatasets(ctx, testProject)
	requireNoError(t, err)

	if len(got) != 3 || got[0].DatasetID != "a" || got[1].DatasetID != "b" || got[2].DatasetID != "c" {
		t.Fatalf("list not deterministically ordered: %+v", got)
	}
}

func TestInsertTableNestedRecordRoundTrip(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	_, err := m.InsertDataset(ctx, testProject, &driver.Dataset{DatasetID: "ds1"})
	requireNoError(t, err)

	schema := []driver.Field{
		{Name: "id", Type: "INTEGER", Mode: "REQUIRED"},
		{Name: "name", Type: "STRING"}, // no mode -> default NULLABLE downstream
		{Name: "addr", Type: "RECORD", Mode: "NULLABLE", Fields: []driver.Field{
			{Name: "city", Type: "STRING"},
			{Name: "zip", Type: "STRING", Mode: "REQUIRED"},
		}},
	}

	created, err := m.InsertTable(ctx, testProject, "ds1", &driver.Table{TableID: "t1", Schema: schema})
	requireNoError(t, err)

	if created.Type != tableTypeTable {
		t.Fatalf("type = %q, want TABLE", created.Type)
	}

	got, err := m.GetTable(ctx, testProject, "ds1", "t1")
	requireNoError(t, err)

	if len(got.Schema) != 3 {
		t.Fatalf("schema len = %d", len(got.Schema))
	}

	rec := got.Schema[2]
	if rec.Type != "RECORD" || len(rec.Fields) != 2 || rec.Fields[1].Name != "zip" || rec.Fields[1].Mode != "REQUIRED" {
		t.Fatalf("nested RECORD did not round-trip: %+v", rec)
	}
}

func TestInsertTableViewImpliesType(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	_, err := m.InsertDataset(ctx, testProject, &driver.Dataset{DatasetID: "ds1"})
	requireNoError(t, err)

	created, err := m.InsertTable(ctx, testProject, "ds1", &driver.Table{
		TableID: "v1",
		View:    &driver.ViewDefinition{Query: "SELECT 1", UseLegacySQL: false},
	})
	requireNoError(t, err)

	if created.Type != tableTypeView {
		t.Fatalf("view table type = %q, want VIEW", created.Type)
	}

	if created.View == nil || created.View.Query != "SELECT 1" {
		t.Fatalf("view query did not round-trip: %+v", created.View)
	}
}

func TestDefaultAccessNamesCreator(t *testing.T) {
	const sa = "sa@proj-1.iam.gserviceaccount.com"

	for _, tc := range []struct{ name, id, sent, want string }{
		{"service account", "sa", sa, sa},
		{"no email", "none", "", creatorEmail},
	} {
		m := newMock(t)
		_, err := m.InsertDataset(context.Background(), testProject,
			&driver.Dataset{DatasetID: tc.id, CreatorEmail: tc.sent})
		requireNoError(t, err)

		got, err := m.GetDataset(context.Background(), testProject, tc.id)
		requireNoError(t, err)

		want := driver.AccessEntry{Role: roleOwner, UserByEmail: tc.want}
		if !slices.ContainsFunc(got.Access, func(e driver.AccessEntry) bool { return reflect.DeepEqual(e, want) }) {
			t.Errorf("%s: access = %+v, want %+v", tc.name, got.Access, want)
		}

		if got.CreatorEmail != "" {
			t.Errorf("%s: stored creator email = %q, want none", tc.name, got.CreatorEmail)
		}
	}
}

func TestInsertTableIgnoresType(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	_, err := m.InsertDataset(ctx, testProject, &driver.Dataset{DatasetID: "ds1"})
	requireNoError(t, err)

	for _, tc := range []struct {
		id, sent, want string
		view           *driver.ViewDefinition
	}{
		{"mv", "MATERIALIZED_VIEW", tableTypeTable, nil},
		{"bogus", "FROBNICATE", tableTypeTable, nil},
		{"view", tableTypeTable, tableTypeView, &driver.ViewDefinition{Query: "SELECT 1"}},
	} {
		created, err := m.InsertTable(ctx, testProject, "ds1", &driver.Table{TableID: tc.id, Type: tc.sent, View: tc.view})
		requireNoError(t, err)

		if created.Type != tc.want {
			t.Errorf("%s: type = %q, want %q", tc.id, created.Type, tc.want)
		}
	}
}

func TestSnapshotRoundTrip(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	const partitionLifetime = 86400000
	_, err := m.InsertDataset(ctx, testProject, &driver.Dataset{
		DatasetID: "ds1", Labels: map[string]string{"k": "v"}, DefaultPartitionExpirationMs: partitionLifetime,
	})
	requireNoError(t, err)
	_, err = m.InsertTable(ctx, testProject, "ds1", &driver.Table{
		TableID:          "t1",
		TimePartitioning: &driver.TimePartitioning{Type: "DAY"},
		Schema:           []driver.Field{{Name: "c", Type: "STRING", Mode: "NULLABLE"}},
	})
	requireNoError(t, err)

	data, err := snapshottest.Take(ctx, m, snapshot.Options{IncludeBodies: true})
	requireNoError(t, err)

	restored := New(config.NewOptions())
	requireNoError(t, restored.Restore(ctx, data))

	ds, err := restored.GetDataset(ctx, testProject, "ds1")
	requireNoError(t, err)

	if ds.Labels["k"] != "v" {
		t.Fatalf("dataset label lost after restore: %+v", ds)
	}

	tbl, err := restored.GetTable(ctx, testProject, "ds1", "t1")
	requireNoError(t, err)

	if ds.DefaultPartitionExpirationMs != partitionLifetime || tbl.TimePartitioning == nil ||
		tbl.TimePartitioning.ExpirationMs != partitionLifetime {
		t.Fatalf("partition expiration lost after restore: dataset=%d, table=%+v", ds.DefaultPartitionExpirationMs, tbl.TimePartitioning)
	}

	if len(tbl.Schema) != 1 || tbl.Schema[0].Name != "c" {
		t.Fatalf("table schema lost after restore: %+v", tbl)
	}
}

// TestViewUseLegacySQL covers the dialect of a view: a plain bool that is taken
// as it is, unless UseLegacySQLOmitted says that the request left it out.
func TestViewUseLegacySQL(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	_, err := m.InsertDataset(ctx, testProject, &driver.Dataset{DatasetID: "ds1"})
	requireNoError(t, err)

	wantView := func(tbl *driver.Table, err error, query string, legacy bool) {
		t.Helper()
		requireNoError(t, err)

		if want := (driver.ViewDefinition{Query: query, UseLegacySQL: legacy}); *tbl.View != want {
			t.Fatalf("view = %+v, want %+v", *tbl.View, want)
		}
	}

	insert := func(id string, view driver.ViewDefinition) (*driver.Table, error) {
		return m.InsertTable(ctx, testProject, "ds1", &driver.Table{TableID: id, View: &view})
	}

	tbl, err := insert("std", driver.ViewDefinition{Query: "SELECT 1", UseLegacySQL: false})
	wantView(tbl, err, "SELECT 1", false)

	tbl, err = insert("legacy", driver.ViewDefinition{Query: "SELECT 1", UseLegacySQL: true})
	wantView(tbl, err, "SELECT 1", true)

	tbl, err = insert("omitted", driver.ViewDefinition{Query: "SELECT 1", UseLegacySQLOmitted: true})
	wantView(tbl, err, "SELECT 1", true)

	// Changing a returned view must not reach the stored one.
	tbl.View.UseLegacySQL = false
	tbl, err = m.GetTable(ctx, testProject, "ds1", "omitted")
	wantView(tbl, err, "SELECT 1", true)

	omitted := &driver.TablePatch{View: &driver.ViewDefinition{Query: "SELECT 2", UseLegacySQLOmitted: true}}
	explicit := &driver.TablePatch{View: &driver.ViewDefinition{UseLegacySQL: false}}

	for id, legacy := range map[string]bool{"std": false, "legacy": true} {
		tbl, err = m.PatchTable(ctx, testProject, "ds1", id, omitted)
		wantView(tbl, err, "SELECT 2", legacy)

		tbl, err = m.PatchTable(ctx, testProject, "ds1", id, explicit)
		wantView(tbl, err, "SELECT 2", false)

		clearQuery := &driver.TablePatch{View: &driver.ViewDefinition{UseLegacySQL: true}, ViewQueryNull: true}
		if _, err := m.PatchTable(ctx, testProject, "ds1", id, clearQuery); !cerrors.IsInvalidArgument(err) {
			t.Fatalf("remove view query = %v, want InvalidArgument", err)
		}

		tbl, err = m.GetTable(ctx, testProject, "ds1", id)
		wantView(tbl, err, "SELECT 2", false)

		tbl, err = m.UpdateTable(ctx, testProject, "ds1", id, omitted)
		wantView(tbl, err, "SELECT 2", true)
	}
}

func TestGetDatasetView(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	full, err := m.InsertDataset(ctx, testProject, &driver.Dataset{DatasetID: "ds1", Description: "d"})
	requireNoError(t, err)

	metadata := *full
	metadata.Access = nil

	acl := driver.Dataset{
		ProjectID: testProject, DatasetID: "ds1", Etag: full.Etag, Access: full.Access,
		CreationTime: full.CreationTime, LastModifiedTime: full.LastModifiedTime,
	}

	for view, want := range map[string]*driver.Dataset{
		"":                             full,
		driver.DatasetViewUnspecified:  full,
		driver.DatasetViewBasic:        full,
		driver.DatasetViewBasicReplica: full,
		driver.DatasetViewFull:         full,
		driver.DatasetViewMetadata:     &metadata,
		driver.DatasetViewACL:          &acl,
	} {
		got, err := m.GetDatasetView(ctx, testProject, "ds1", view)
		requireNoError(t, err)

		if !reflect.DeepEqual(got, want) {
			t.Errorf("view %q = %+v, want %+v", view, got, want)
		}
	}

	if _, err := m.GetDatasetView(ctx, testProject, "ds1", "SOME"); !cerrors.IsInvalidArgument(err) {
		t.Errorf("unknown view = %v, want InvalidArgument", err)
	}

	if _, err := m.GetDatasetView(ctx, testProject, "absent", "SOME"); !cerrors.IsNotFound(err) {
		t.Errorf("absent dataset = %v, want NotFound", err)
	}
}

func TestGetTableView(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	_, err := m.InsertDataset(ctx, testProject, &driver.Dataset{DatasetID: "ds1"})
	requireNoError(t, err)

	full, err := m.InsertTable(ctx, testProject, "ds1", &driver.Table{TableID: "t1", NumRows: 2, NumBytes: 16})
	requireNoError(t, err)

	basic := *full
	basic.NumRows, basic.NumBytes, basic.LastModifiedTime = 0, 0, time.Time{}

	for view, want := range map[string]*driver.Table{
		"":                           full,
		driver.TableViewUnspecified:  full,
		driver.TableViewStorageStats: full,
		driver.TableViewFull:         full,
		driver.TableViewBasic:        &basic,
	} {
		got, err := m.GetTableView(ctx, testProject, "ds1", "t1", view)
		requireNoError(t, err)

		if !reflect.DeepEqual(got, want) {
			t.Errorf("view %q = %+v, want %+v", view, got, want)
		}
	}

	if _, err := m.GetTableView(ctx, testProject, "ds1", "t1", "SOME"); !cerrors.IsInvalidArgument(err) {
		t.Errorf("unknown view = %v, want InvalidArgument", err)
	}

	if _, err := m.GetTableView(ctx, testProject, "ds1", "absent", "SOME"); !cerrors.IsNotFound(err) {
		t.Errorf("absent table = %v, want NotFound", err)
	}
}

// TestTableModeDefaults gives a field that names no mode NULLABLE, nested
// fields too, on an insert and on a patch.
func TestTableModeDefaults(t *testing.T) {
	m, ctx := newMock(t), t.Context()

	_, err := m.InsertDataset(ctx, testProject, &driver.Dataset{DatasetID: "ds1"})
	requireNoError(t, err)

	schema := []driver.Field{{Name: "addr", Type: "RECORD", Mode: "REPEATED", Fields: []driver.Field{{Name: "zip", Type: "STRING"}}}}

	created, err := m.InsertTable(ctx, testProject, "ds1", &driver.Table{TableID: "t1", Schema: schema})
	requireNoError(t, err)

	patched, err := m.PatchTable(ctx, testProject, "ds1", "t1", &driver.TablePatch{SchemaSet: true, Schema: schema})
	requireNoError(t, err)

	for name, tbl := range map[string]*driver.Table{"insert": created, "patch": patched} {
		if f := tbl.Schema[0]; f.Mode != "REPEATED" || f.Fields[0].Mode != "NULLABLE" {
			t.Errorf("%s: schema = %+v", name, tbl.Schema)
		}
	}

	if schema[0].Fields[0].Mode != "" {
		t.Error("the caller's schema changed")
	}
}

// TestPatchTimePartitioningMerge keeps omitted timePartitioning fields on PATCH
// and checks the merged spec.
func TestPatchTimePartitioningMerge(t *testing.T) {
	m, ctx := newMock(t), t.Context()

	_, err := m.InsertDataset(ctx, testProject, &driver.Dataset{DatasetID: "ds1"})
	requireNoError(t, err)

	_, err = m.InsertTable(ctx, testProject, "ds1", &driver.Table{
		TableID:          "p1",
		TimePartitioning: &driver.TimePartitioning{Type: "HOUR", Field: "ts"},
	})
	requireNoError(t, err)

	patched, err := m.PatchTable(ctx, testProject, "ds1", "p1", &driver.TablePatch{
		TimePartitioning: &driver.TimePartitioning{ExpirationMs: 432000000},
	})
	requireNoError(t, err)

	want := driver.TimePartitioning{Type: "HOUR", Field: "ts", ExpirationMs: 432000000}
	if patched.TimePartitioning == nil || *patched.TimePartitioning != want {
		t.Fatalf("timePartitioning = %+v, want %+v", patched.TimePartitioning, want)
	}

	// An omitted expirationMs keeps the existing one on PATCH.
	patched, err = m.PatchTable(ctx, testProject, "ds1", "p1", &driver.TablePatch{
		TimePartitioning: &driver.TimePartitioning{Type: "HOUR"},
	})
	requireNoError(t, err)

	if patched.TimePartitioning == nil || *patched.TimePartitioning != want {
		t.Fatalf("timePartitioning = %+v, want %+v", patched.TimePartitioning, want)
	}

	// Negative expiration on PATCH is still rejected and leaves the table unchanged.
	if _, err := m.PatchTable(ctx, testProject, "ds1", "p1", &driver.TablePatch{
		TimePartitioning: &driver.TimePartitioning{ExpirationMs: -1},
	}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("negative expirationMs = %v, want InvalidArgument", err)
	}

	// Explicitly setting expirationMs to 0 on PATCH clears it.
	patched, err = m.PatchTable(ctx, testProject, "ds1", "p1", &driver.TablePatch{
		TimePartitioning:       &driver.TimePartitioning{},
		PartitionExpirationSet: true,
	})
	requireNoError(t, err)

	want.ExpirationMs = 0
	if patched.TimePartitioning == nil || *patched.TimePartitioning != want {
		t.Fatalf("after clearing expiration = %+v, want %+v", patched.TimePartitioning, want)
	}

	// A PATCH without a spec, which is what null decodes to, keeps the scheme.
	patched, err = m.PatchTable(ctx, testProject, "ds1", "p1", &driver.TablePatch{})
	requireNoError(t, err)

	if patched.TimePartitioning == nil || *patched.TimePartitioning != want {
		t.Fatalf("after an empty patch = %+v, want %+v", patched.TimePartitioning, want)
	}

	// PUT replaces timePartitioning rather than merging, so missing type fails.
	if _, err := m.UpdateTable(ctx, testProject, "ds1", "p1", &driver.TablePatch{
		TimePartitioning: &driver.TimePartitioning{ExpirationMs: 432000000},
	}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("PUT without type = %v, want InvalidArgument", err)
	}
}

func TestTablePartitioningSchemeImmutable(t *testing.T) {
	m, ctx := newMock(t), t.Context()
	_, err := m.InsertDataset(ctx, testProject, &driver.Dataset{DatasetID: "ds"})
	requireNoError(t, err)

	before, err := m.InsertTable(ctx, testProject, "ds", &driver.Table{
		TableID:          "events",
		TimePartitioning: &driver.TimePartitioning{Type: "HOUR", Field: "ts", ExpirationMs: 86400000},
	})
	requireNoError(t, err)

	for _, tc := range []struct {
		name    string
		replace bool
		spec    *driver.TimePartitioning
	}{
		{"patch type", false, &driver.TimePartitioning{Type: "DAY"}},
		{"patch field", false, &driver.TimePartitioning{Field: "other"}},
		{"put type", true, &driver.TimePartitioning{Type: "DAY", Field: "ts"}},
		{"put field", true, &driver.TimePartitioning{Type: "HOUR", Field: "other"}},
		{"put without partitioning", true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			write := m.PatchTable
			if tc.replace {
				write = m.UpdateTable
			}

			_, err := write(ctx, testProject, "ds", "events", &driver.TablePatch{TimePartitioning: tc.spec})
			if !cerrors.IsInvalidArgument(err) {
				t.Fatalf("change scheme = %v, want InvalidArgument", err)
			}

			after, err := m.GetTable(ctx, testProject, "ds", "events")
			requireNoError(t, err)

			if !reflect.DeepEqual(after, before) {
				t.Fatalf("table changed after rejection: %+v, want %+v", after, before)
			}
		})
	}

	_, err = m.InsertTable(ctx, testProject, "ds", &driver.Table{TableID: "plain"})
	requireNoError(t, err)

	_, err = m.PatchTable(ctx, testProject, "ds", "plain", &driver.TablePatch{
		TimePartitioning: &driver.TimePartitioning{Type: "DAY"},
	})
	if !cerrors.IsInvalidArgument(err) {
		t.Fatalf("add partitioning = %v, want InvalidArgument", err)
	}
}

func TestDefaultTableExpirationOverflow(t *testing.T) {
	m, ctx := newMock(t), t.Context()
	ds, err := m.InsertDataset(ctx, testProject, &driver.Dataset{
		DatasetID: "ds",
	})
	requireNoError(t, err)

	last := time.Date(9999, time.December, 31, 23, 59, 59, 999000000, time.UTC)
	maxLifetime := last.UnixMilli() - ds.CreationTime.UnixMilli()

	for _, lifetime := range []int64{math.MaxInt64, math.MaxInt64 - ds.CreationTime.UnixMilli(), maxLifetime + 1} {
		_, err = m.PatchDataset(ctx, testProject, "ds", &driver.DatasetPatch{DefaultTableExpirationMs: &lifetime})
		requireNoError(t, err)

		_, err = m.InsertTable(ctx, testProject, "ds", &driver.Table{TableID: "t"})
		if !cerrors.IsInvalidArgument(err) {
			t.Fatalf("lifetime %d = %v, want InvalidArgument", lifetime, err)
		}

		if _, err := m.GetTable(ctx, testProject, "ds", "t"); !cerrors.IsNotFound(err) {
			t.Fatalf("read after rejected insert = %v, want NotFound", err)
		}

		_, err = snapshottest.Take(ctx, m, snapshot.Options{})
		requireNoError(t, err)
	}

	_, err = m.PatchDataset(ctx, testProject, "ds", &driver.DatasetPatch{DefaultTableExpirationMs: &maxLifetime})
	requireNoError(t, err)

	tbl, err := m.InsertTable(ctx, testProject, "ds", &driver.Table{TableID: "t"})
	requireNoError(t, err)

	data, err := snapshottest.Take(ctx, m, snapshot.Options{})
	requireNoError(t, err)

	restored := newMock(t)
	requireNoError(t, restored.Restore(ctx, data))

	got, err := restored.GetTable(ctx, testProject, "ds", "t")
	requireNoError(t, err)

	if !tbl.ExpirationTime.Equal(last) || !got.ExpirationTime.Equal(last) {
		t.Fatalf("expiration before and after restore = %v, %v, want %v", tbl.ExpirationTime, got.ExpirationTime, last)
	}
}

// TestExplicitExpirationPastSnapshotYear rejects an expiration that a snapshot
// cannot encode, on insert, patch and update.
func TestExplicitExpirationPastSnapshotYear(t *testing.T) {
	m, ctx := newMock(t), t.Context()
	_, err := m.InsertDataset(ctx, testProject, &driver.Dataset{DatasetID: "ds"})
	requireNoError(t, err)

	want, err := m.InsertTable(ctx, testProject, "ds", &driver.Table{TableID: "t"})
	requireNoError(t, err)

	tooLate := time.UnixMilli(math.MaxInt64)
	patch := &driver.TablePatch{ExpirationTime: &tooLate}

	for name, write := range map[string]func() error{
		"insert": func() error {
			_, err := m.InsertTable(ctx, testProject, "ds", &driver.Table{TableID: "late", ExpirationTime: tooLate})
			return err
		},
		"patch": func() error {
			_, err := m.PatchTable(ctx, testProject, "ds", "t", patch)
			return err
		},
		"update": func() error {
			_, err := m.UpdateTable(ctx, testProject, "ds", "t", patch)
			return err
		},
	} {
		if err := write(); !cerrors.IsInvalidArgument(err) {
			t.Fatalf("%s = %v, want InvalidArgument", name, err)
		}

		_, err = snapshottest.Take(ctx, m, snapshot.Options{})
		requireNoError(t, err)
	}

	if _, err := m.GetTable(ctx, testProject, "ds", "late"); !cerrors.IsNotFound(err) {
		t.Fatalf("read after rejected insert = %v, want NotFound", err)
	}

	got, err := m.GetTable(ctx, testProject, "ds", "t")
	requireNoError(t, err)

	if !got.ExpirationTime.IsZero() || got.Etag != want.Etag {
		t.Fatalf("table changed by a rejected write: %+v", got)
	}
}

func TestViewRequiresQuery(t *testing.T) {
	m, ctx := newMock(t), t.Context()
	_, err := m.InsertDataset(ctx, testProject, &driver.Dataset{DatasetID: "ds"})
	requireNoError(t, err)

	empty := &driver.ViewDefinition{UseLegacySQL: true}

	if _, err := m.InsertTable(ctx, testProject, "ds", &driver.Table{TableID: "v", View: empty}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("insert view without query = %v, want InvalidArgument", err)
	}

	if _, err := m.GetTable(ctx, testProject, "ds", "v"); !cerrors.IsNotFound(err) {
		t.Fatalf("read after rejected insert = %v, want NotFound", err)
	}

	view, err := m.InsertTable(ctx, testProject, "ds", &driver.Table{TableID: "v", View: &driver.ViewDefinition{Query: "SELECT 1"}})
	requireNoError(t, err)

	plain, err := m.InsertTable(ctx, testProject, "ds", &driver.Table{TableID: "t"})
	requireNoError(t, err)

	patch := &driver.TablePatch{View: empty}

	if _, err := m.UpdateTable(ctx, testProject, "ds", "v", patch); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("update view without query = %v, want InvalidArgument", err)
	}

	if _, err := m.PatchTable(ctx, testProject, "ds", "t", patch); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("patch view without query onto a table = %v, want InvalidArgument", err)
	}

	for _, want := range []*driver.Table{view, plain} {
		got, err := m.GetTable(ctx, testProject, "ds", want.TableID)
		requireNoError(t, err)

		if got.Etag != want.Etag || got.Type != want.Type {
			t.Fatalf("%s changed by a rejected write: %+v", want.TableID, got)
		}
	}
}

// TestDefaultPartitionExpirationOverridesTable ensures defaultPartitionExpirationMs
// propagates to partitioned tables and suppresses defaultTableExpirationMs.
func TestDefaultPartitionExpirationOverridesTable(t *testing.T) {
	m, ctx := newMock(t), t.Context()

	ds, err := m.InsertDataset(ctx, testProject, &driver.Dataset{
		DatasetID:                    "ds1",
		DefaultTableExpirationMs:     7200000,
		DefaultPartitionExpirationMs: 86400000,
	})
	requireNoError(t, err)

	if ds.DefaultPartitionExpirationMs != 86400000 {
		t.Fatalf("defaultPartitionExpirationMs = %d, want 86400000", ds.DefaultPartitionExpirationMs)
	}

	// Non-partitioned table gets defaultTableExpirationMs.
	plain, err := m.InsertTable(ctx, testProject, "ds1", &driver.Table{TableID: "plain"})
	requireNoError(t, err)

	if want := plain.CreationTime.Add(7200000 * time.Millisecond); !plain.ExpirationTime.Equal(want) {
		t.Fatalf("plain expirationTime = %v, want %v", plain.ExpirationTime, want)
	}

	// Partitioned table ignores defaultTableExpirationMs and inherits defaultPartitionExpirationMs.
	part, err := m.InsertTable(ctx, testProject, "ds1", &driver.Table{
		TableID:          "part",
		TimePartitioning: &driver.TimePartitioning{Type: "DAY"},
	})
	requireNoError(t, err)

	if !part.ExpirationTime.IsZero() {
		t.Fatalf("partitioned table expirationTime = %v, want zero", part.ExpirationTime)
	}

	if part.TimePartitioning == nil || part.TimePartitioning.ExpirationMs != 86400000 {
		t.Fatalf("partitioned table timePartitioning = %+v, want expirationMs=86400000", part.TimePartitioning)
	}

	// Explicit timePartitioning.expirationMs overrides the default, still no table expiration.
	explicit, err := m.InsertTable(ctx, testProject, "ds1", &driver.Table{
		TableID:          "explicit",
		TimePartitioning: &driver.TimePartitioning{Type: "DAY", ExpirationMs: 172800000},
	})
	requireNoError(t, err)

	if !explicit.ExpirationTime.IsZero() || explicit.TimePartitioning.ExpirationMs != 172800000 {
		t.Fatalf("explicit table = exp:%v tp:%+v, want zero exp and 172800000", explicit.ExpirationTime, explicit.TimePartitioning)
	}

	// Clearing defaultPartitionExpirationMs lets new partitioned tables inherit defaultTableExpirationMs again.
	var zero int64
	_, err = m.PatchDataset(ctx, testProject, "ds1", &driver.DatasetPatch{DefaultPartitionExpirationMs: &zero})
	requireNoError(t, err)

	after, err := m.InsertTable(ctx, testProject, "ds1", &driver.Table{
		TableID:          "after",
		TimePartitioning: &driver.TimePartitioning{Type: "DAY"},
	})
	requireNoError(t, err)

	if want := after.CreationTime.Add(7200000 * time.Millisecond); !after.ExpirationTime.Equal(want) {
		t.Fatalf("after expirationTime = %v, want %v", after.ExpirationTime, want)
	}

	if after.TimePartitioning.ExpirationMs != 0 {
		t.Fatalf("after timePartitioning.expirationMs = %d, want 0", after.TimePartitioning.ExpirationMs)
	}
}

// TestIfMatchWildcardOnProvider checks that IfMatch ["*"] matches any etag directly
// in the provider, not only in the HTTP handler.
func TestIfMatchWildcardOnProvider(t *testing.T) {
	m, ctx := newMock(t), t.Context()

	_, err := m.InsertDataset(ctx, testProject, &driver.Dataset{DatasetID: "ds1"})
	requireNoError(t, err)

	if _, err := m.PatchDataset(ctx, testProject, "ds1", &driver.DatasetPatch{
		IfMatch: []string{"*"},
		Etag:    "stale",
	}); err != nil {
		t.Fatalf("IfMatch * on dataset = %v, want nil", err)
	}

	_, err = m.InsertTable(ctx, testProject, "ds1", &driver.Table{TableID: "t1"})
	requireNoError(t, err)

	if _, err := m.PatchTable(ctx, testProject, "ds1", "t1", &driver.TablePatch{
		IfMatch: []string{"*"},
		Etag:    "stale",
	}); err != nil {
		t.Fatalf("IfMatch * on table = %v, want nil", err)
	}
}

func TestTableFirstSchemaAllowsRequired(t *testing.T) {
	ctx := context.Background()
	for _, update := range []bool{false, true} {
		m := newMock(t)
		if _, err := m.InsertDataset(ctx, testProject, &driver.Dataset{DatasetID: "ds1"}); err != nil {
			t.Fatal(err)
		}
		if _, err := m.InsertTable(ctx, testProject, "ds1", &driver.Table{TableID: "t1"}); err != nil {
			t.Fatal(err)
		}
		schema := []driver.Field{{Name: "id", Type: "STRING", Mode: "REQUIRED"}, {Name: "n", Type: "INT64"}}
		var err error
		if update {
			_, err = m.UpdateTable(ctx, testProject, "ds1", "t1", &driver.TablePatch{SchemaSet: true, Schema: schema})
		} else {
			_, err = m.PatchTable(ctx, testProject, "ds1", "t1", &driver.TablePatch{SchemaSet: true, Schema: schema})
		}
		if err != nil {
			t.Fatalf("update=%v: first schema with REQUIRED rejected: %v", update, err)
		}
	}
}

func TestTableSchemaChangeRejectsMiddleInsertion(t *testing.T) {
	old := []driver.Field{{Name: "a", Type: "STRING"}, {Name: "b", Type: "STRING"}}
	mid := []driver.Field{{Name: "a", Type: "STRING"}, {Name: "x", Type: "STRING"}, {Name: "b", Type: "STRING"}}
	if err := validateSchemaChange(old, mid); err == nil {
		t.Fatal("middle insertion accepted")
	}
	appended := []driver.Field{{Name: "a", Type: "STRING"}, {Name: "b", Type: "STRING"}, {Name: "x", Type: "STRING"}}
	if err := validateSchemaChange(old, appended); err != nil {
		t.Fatalf("append rejected: %v", err)
	}
}

func TestPatchRemovesLabels(t *testing.T) {
	m, ctx := newMock(t), t.Context()
	labels := map[string]string{"team": "data", "env": "test"}
	_, err := m.InsertDataset(ctx, testProject, &driver.Dataset{DatasetID: "ds", Labels: labels})
	requireNoError(t, err)
	_, err = m.InsertTable(ctx, testProject, "ds", &driver.Table{TableID: "t", Labels: labels})
	requireNoError(t, err)

	for _, tc := range []struct {
		remove []string
		want   map[string]string
	}{
		{[]string{"env"}, map[string]string{"team": "data"}},
		{nil, nil},
	} {
		ds, err := m.PatchDataset(ctx, testProject, "ds", &driver.DatasetPatch{LabelsSet: true, LabelsRemoved: tc.remove})
		requireNoError(t, err)
		tbl, err := m.PatchTable(ctx, testProject, "ds", "t", &driver.TablePatch{LabelsSet: true, LabelsRemoved: tc.remove})
		requireNoError(t, err)

		if !reflect.DeepEqual(ds.Labels, tc.want) || !reflect.DeepEqual(tbl.Labels, tc.want) {
			t.Fatalf("dataset labels = %v, table labels = %v, want %v", ds.Labels, tbl.Labels, tc.want)
		}
	}
}
