package firestore

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

type object = map[string]any

var adminEpoch = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func newAdminMock(t *testing.T) (*Mock, *config.FakeClock) {
	t.Helper()

	clock := config.NewFakeClock(adminEpoch)
	m := New(config.NewOptions(config.WithClock(clock)))

	if _, err := m.CreateDocumentDatabase(t.Context(), "p", "main-db", object{"locationId": "eur3"}); err != nil {
		t.Fatalf("CreateDocumentDatabase: %v", err)
	}

	return m, clock
}

func assertCode(t *testing.T, err error, code cerrors.Code, want string) {
	t.Helper()

	if cerrors.GetCode(err) != code || !strings.Contains(cerrors.Message(err), want) {
		t.Errorf("error = %v, want %v containing %q", err, code, want)
	}
}

func TestCreateDocumentDatabase(t *testing.T) {
	m, clock := newAdminMock(t)
	ctx := t.Context()

	for _, tc := range []struct {
		id     string
		config object
		want   string
	}{
		{"Bad", object{}, `databaseId "Bad" must be "(default)" or 4-63 lowercase letters`}, // the id is checked first
		{"abc", object{"locationId": "eur3"}, "must be"},
		{"f47ac10b-58cc-4372-a567-0e02b2c3d479", object{"locationId": "eur3"}, "must not be UUID-like"},
		{"other-db", object{"locationId": " ", "type": "BOGUS"}, "locationId is required"},
		{"other-db", object{"locationId": "eur3", "type": "BOGUS"}, `invalid value "BOGUS" for "type"`},
		{"other-db", object{"locationId": "eur3", "type": nil}, `invalid type for "type"`},
		{"other-db", object{"locationId": "eur3", "realtimeUpdatesMode": 9.0}, `invalid enum 9 for "realtimeUpdatesMode"`},
	} {
		_, err := m.CreateDocumentDatabase(ctx, "p", tc.id, tc.config)
		assertInvalid(t, err, tc.want)
	}

	_, err := m.CreateDocumentDatabase(ctx, "p", "main-db", object{"locationId": "eur3"})
	assertCode(t, err, cerrors.AlreadyExists, `database "main-db" already exists`)

	clock.Advance(30 * time.Minute)

	db, err := m.GetDocumentDatabase(ctx, "p", "main-db")
	if err != nil {
		t.Fatal(err)
	}

	want := driver.DocumentDatabase{
		Project: "p", ID: "main-db", LocationID: "eur3", Type: "FIRESTORE_NATIVE", ConcurrencyMode: "OPTIMISTIC",
		AppEngineMode: "DISABLED", PointInTimeRecovery: "POINT_IN_TIME_RECOVERY_DISABLED",
		DeleteProtection: "DELETE_PROTECTION_DISABLED", UID: db.UID, Etag: db.Etag,
		CreateTime: adminEpoch, UpdateTime: adminEpoch, VersionRetention: time.Hour, EarliestVersionTime: adminEpoch,
	}
	if *db != want || db.UID == "" || db.Etag == "" || !m.DatabaseExists("p", "main-db") {
		t.Errorf("database = %+v, want %+v", *db, want)
	}

	_, err = m.CreateDocumentDatabase(ctx, "p", "a-first", object{
		"locationId": "eur3", "type": 2.0, "concurrencyMode": "CONCURRENCY_MODE_UNSPECIFIED",
		"firestoreDataAccessMode": "DATA_ACCESS_MODE_DISABLED",
	})
	if err != nil {
		t.Fatal(err)
	}

	list, err := m.ListDocumentDatabases(ctx, "p")
	if err != nil || len(list) != 2 || list[0].ID != "a-first" || list[0].Type != "DATASTORE_MODE" ||
		list[0].ConcurrencyMode != "OPTIMISTIC" || list[0].FirestoreAccess != "DATA_ACCESS_MODE_DISABLED" {
		t.Errorf("list = %+v, %v", list, err)
	}

	if list, _ = m.ListDocumentDatabases(ctx, "other"); len(list) != 0 {
		t.Errorf("databases of another project = %+v", list)
	}
}

func TestDocumentDatabaseChanges(t *testing.T) {
	m, _ := newAdminMock(t)

	for _, tc := range []struct {
		mask   []string
		config object
		want   string
	}{
		{[]string{"bogus"}, object{}, `invalid updateMask path "bogus"; supported paths: name, type,`},
		{[]string{"type,uid"}, object{}, `cannot update field "uid": output-only`},
		{[]string{"cmekConfig.kmsKeyName"}, object{}, `cannot update field "cmekConfig.kmsKeyName": immutable`},
		{[]string{"name"}, object{"name": "other"}, `resource name "other" must match "projects/p/databases/main-db"`},
	} {
		_, err := m.DocumentDatabaseChanges("p", "main-db", tc.mask, tc.config)
		assertInvalid(t, err, tc.want)
	}

	body := object{"etag": "e", "type": "DATASTORE_MODE", "name": "other"}

	for _, tc := range []struct {
		mask []string
		want object
	}{
		{nil, body},
		{[]string{""}, body},
		{[]string{"concurrency_mode", "type"}, object{"etag": "e", "type": "DATASTORE_MODE", "concurrencyMode": nil}},
	} {
		if got, err := m.DocumentDatabaseChanges("p", "main-db", tc.mask, body); err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("mask %q: %v, %v; want %v", tc.mask, got, err, tc.want)
		}
	}
}

func TestUpdateDocumentDatabase(t *testing.T) {
	m, clock := newAdminMock(t)
	ctx := t.Context()
	before, _ := m.GetDocumentDatabase(ctx, "p", "main-db")

	update := func(changes object, empty bool) (*driver.DocumentDatabase, error) {
		return m.UpdateDocumentDatabase(ctx, "p", "main-db", changes, empty)
	}

	clock.Advance(time.Minute)

	_, err := m.UpdateDocumentDatabase(ctx, "p", "none", object{"type": "BOGUS"}, true)
	assertCode(t, err, cerrors.NotFound, `database "none" not found`)

	_, err = update(object{"etag": "old", "type": "BOGUS"}, true) // the etag is checked first
	assertCode(t, err, cerrors.FailedPrecondition, `database "main-db" etag mismatch: provided "old"`)

	_, err = update(object{"type": "DATASTORE_MODE"}, false)
	assertCode(t, err, cerrors.FailedPrecondition, "the database is not empty")

	_, err = update(object{"type": "DATASTORE_MODE", "concurrencyMode": nil}, true)
	assertCode(t, err, cerrors.InvalidArgument, `invalid type for "concurrencyMode"`)

	same, err := update(object{"etag": before.Etag, "type": "FIRESTORE_NATIVE"}, false)
	if err != nil || same.Etag != before.Etag || same.Type != before.Type || !same.UpdateTime.Equal(before.UpdateTime) {
		t.Errorf("an update without a change = %+v, %v; want %+v", same, err, before)
	}

	next, err := update(object{"type": "DATASTORE_MODE", "pointInTimeRecoveryEnablement": 1.0}, true)
	if err != nil || next.Type != "DATASTORE_MODE" || next.Etag == before.Etag || next.VersionRetention != 7*24*time.Hour ||
		!next.UpdateTime.Equal(adminEpoch.Add(time.Minute)) {
		t.Errorf("updated = %+v, %v", next, err)
	}
}

func TestDeleteDocumentDatabase(t *testing.T) {
	m, _ := newAdminMock(t)
	ctx := t.Context()
	group := driver.DocumentCollectionGroup{Project: "p", Database: "main-db", ID: "c"}

	if _, err := m.CreateDocumentIndex(ctx, group, twoFieldIndex()); err != nil {
		t.Fatal(err)
	}

	if _, err := m.UpdateDocumentField(ctx, group, "f", nil, object{"ttlConfig": object{}}); err != nil {
		t.Fatal(err)
	}

	if err := m.CreateTable(ctx, driver.TableConfig{Name: "p\x00main-db\x00c", PartitionKey: "id"}); err != nil {
		t.Fatal(err)
	}

	protect := func(state string) {
		if _, err := m.UpdateDocumentDatabase(ctx, "p", "main-db", object{"deleteProtectionState": state}, false); err != nil {
			t.Fatal(err)
		}
	}
	protect("DELETE_PROTECTION_ENABLED")

	_, err := m.DeleteDocumentDatabase(ctx, "p", "main-db", "old") // the etag is checked first
	assertCode(t, err, cerrors.FailedPrecondition, "etag mismatch")

	_, err = m.DeleteDocumentDatabase(ctx, "p", "main-db", "")
	assertCode(t, err, cerrors.FailedPrecondition, `database "main-db" has delete protection enabled`)

	protect("DELETE_PROTECTION_DISABLED")

	if db, err := m.DeleteDocumentDatabase(ctx, "p", "main-db", ""); err != nil || db.ID != "main-db" {
		t.Fatalf("delete = %+v, %v", db, err)
	}

	_, err = m.DeleteDocumentDatabase(ctx, "p", "main-db", "")
	assertCode(t, err, cerrors.NotFound, `database "main-db" not found`)

	indexes, _ := m.ListDocumentIndexes(ctx, group)
	fields, _ := m.ListDocumentFields(ctx, group)
	tables, _ := m.ListTables(ctx)

	if len(indexes)+len(fields)+len(tables) != 0 || m.DatabaseExists("p", "main-db") {
		t.Errorf("left after delete: indexes %v, fields %v, tables %q", indexes, fields, tables)
	}
}

func twoFieldIndex() object {
	return object{"fields": []any{
		object{"fieldPath": "a", "order": "ASCENDING"}, object{"fieldPath": "b", "order": 2.0},
	}}
}

func TestCreateDocumentIndex(t *testing.T) {
	m, _ := newAdminMock(t)
	ctx := t.Context()
	group := driver.DocumentCollectionGroup{Project: "p", Database: "main-db", ID: "c"}
	fields := func(f ...any) object { return object{"fields": f} }
	a := object{"fieldPath": "a", "order": "ASCENDING"}

	for _, tc := range []struct {
		config object
		want   string
	}{
		{object{"queryScope": "BOGUS", "apiScope": "BOGUS"}, `invalid value "BOGUS" for "queryScope"`},
		{object{"fields": []any{a, a}, "density": "BOGUS"}, `invalid value "BOGUS" for "density"`},
		{fields(a, object{"order": "ASCENDING"}), "index.fields[1].fieldPath must not be empty"},
		{fields(), "index.fields must have 2 to 100 fields, got 0"},
		{fields(a), `this index is not necessary, configure field "a" using single field index controls`},
		{fields(a, "x"), "invalid index field"},
		{fields(object{"fieldPath": "a", "order": 1.0, "arrayConfig": 1.0}, "x"),
			"Invalid value at 'index.fields[0]' (oneof), oneof field 'value_mode' is already set to 'order'. Cannot set 'arrayConfig'"},
	} {
		_, err := m.CreateDocumentIndex(ctx, group, tc.config)
		assertInvalid(t, err, tc.want)
	}

	ix, err := m.CreateDocumentIndex(ctx, group, twoFieldIndex())
	if err != nil {
		t.Fatal(err)
	}

	want := []driver.DocumentIndexField{{FieldPath: "a", Order: "ASCENDING"}, {FieldPath: "b", Order: "DESCENDING"}}
	if ix.QueryScope != "COLLECTION" || ix.APIScope != "ANY_API" || !reflect.DeepEqual(ix.Fields, want) {
		t.Errorf("index = %+v", ix)
	}

	// Standard edition adds __name__ in the direction of the last field.
	explicit := twoFieldIndex()
	explicit["fields"] = append(explicit["fields"].([]any), object{"fieldPath": "__name__", "order": "DESCENDING"})

	for _, same := range []object{twoFieldIndex(), explicit} {
		_, err = m.CreateDocumentIndex(ctx, group, same)
		assertCode(t, err, cerrors.AlreadyExists,
			"index already exists: projects/p/databases/main-db/collectionGroups/c/indexes/"+ix.ID)
	}

	ix.Fields[0].FieldPath = "changed" // a result is the caller's own copy

	got, err := m.GetDocumentIndex(ctx, group, ix.ID)
	if err != nil || !reflect.DeepEqual(got.Fields, want) {
		t.Errorf("stored index = %+v, %v", got, err)
	}

	for id, n := range map[string]int{"c": 1, "-": 1, "other": 0} {
		if list, err := m.ListDocumentIndexes(ctx, driver.DocumentCollectionGroup{Project: "p", Database: "main-db", ID: id}); err != nil ||
			len(list) != n {
			t.Errorf("indexes of group %q = %+v, %v; want %d", id, list, err, n)
		}
	}

	if err := m.DeleteDocumentIndex(ctx, group, ix.ID); err != nil {
		t.Fatal(err)
	}

	_, err = m.GetDocumentIndex(ctx, group, ix.ID)
	for _, err := range []error{err, m.DeleteDocumentIndex(ctx, group, ix.ID)} {
		assertCode(t, err, cerrors.NotFound, "not found")
	}
}

func TestUpdateDocumentField(t *testing.T) {
	m, _ := newAdminMock(t)
	ctx := t.Context()
	group := driver.DocumentCollectionGroup{Project: "p", Database: "main-db", ID: "c"}
	oneIndex := object{"indexes": []any{object{"fields": []any{object{"fieldPath": "f", "order": "ASCENDING"}}}}}

	for _, tc := range []struct {
		mask   []string
		config object
		want   string
	}{
		{[]string{"name"}, object{"ttlConfig": 1.0}, `cannot update field "name": resource name cannot be changed`},
		{[]string{"bogus"}, object{}, `invalid updateMask path "bogus"; supported paths: indexConfig, ttlConfig`},
		{[]string{"indexConfig"}, object{"ttlConfig": "x"}, `Invalid value at 'field.ttlConfig' (google.firestore.admin.v1.Field.TtlConfig), "x"`},
		{nil, object{"indexConfig": object{"indexes": []any{"x"}}}, "invalid index config index"},
	} {
		_, err := m.UpdateDocumentField(ctx, group, "f", tc.mask, tc.config)
		assertInvalid(t, err, tc.want)
	}

	if list, _ := m.ListDocumentFields(ctx, group); len(list) != 0 {
		t.Errorf("a refused update stored %+v", list)
	}

	f, err := m.UpdateDocumentField(ctx, group, "f", nil, object{"indexConfig": oneIndex, "ttlConfig": object{}})
	if err != nil || !f.HasIndexConfig || !f.TTLEnabled || len(f.Indexes) != 1 || f.Indexes[0].QueryScope != "COLLECTION" {
		t.Fatalf("field = %+v, %v", f, err)
	}

	f.Indexes[0].Fields[0].FieldPath = "changed" // a result is the caller's own copy

	// A masked property the config lacks is cleared, the other one stays.
	f, err = m.UpdateDocumentField(ctx, group, "f", []string{"ttl_config"}, object{})
	if err != nil || f.TTLEnabled || !f.HasIndexConfig || f.Indexes[0].Fields[0].FieldPath != "f" {
		t.Errorf("field = %+v, %v", f, err)
	}

	f, err = m.GetDocumentField(ctx, group, "never")
	if err != nil || !reflect.DeepEqual(*f, driver.DocumentField{Group: group, Path: "never"}) {
		t.Errorf("unconfigured field = %+v, %v", f, err)
	}
}

// The admin records keep the JSON form of the snapshots that the admin API
// wrote when it held them itself.
func TestAdminRecordsSnapshot(t *testing.T) {
	const saved = `{"databases":[{"project":"p","databaseId":"main-db","locationId":"eur3","type":"FIRESTORE_NATIVE",` +
		`"concurrencyMode":"OPTIMISTIC","appEngineMode":"DISABLED","pointInTimeRecovery":"POINT_IN_TIME_RECOVERY_DISABLED",` +
		`"deleteProtection":"DELETE_PROTECTION_DISABLED","uid":"u","etag":"e","createTime":"2026-01-02T03:04:05Z",` +
		`"updateTime":"2026-01-02T03:04:05Z","realtimeUpdates":"REALTIME_UPDATES_MODE_ENABLED",` +
		`"firestoreAccess":"DATA_ACCESS_MODE_ENABLED","mongodbDataAccess":"DATA_ACCESS_MODE_DISABLED"}],` +
		`"indexes":[{"project":"p","database":"main-db","collectionGroup":"c","indexId":"i","queryScope":"COLLECTION",` +
		`"apiScope":"ANY_API","fields":[{"fieldPath":"a","order":"ASCENDING"},{"fieldPath":"b","arrayConfig":"CONTAINS"}]}],` +
		`"fields":[{"project":"p","database":"main-db","collectionGroup":"c","fieldPath":"f","hasIndexConfig":true,` +
		`"indexes":[{"queryScope":"COLLECTION","fields":[{"fieldPath":"f","order":"ASCENDING"}]}],"ttlEnabled":true}]}`

	m := New(config.NewOptions())
	if err := m.Restore(t.Context(), json.RawMessage(`{"version":2,"databases":["p\u0000main-db"],"admin":`+saved+`}`)); err != nil {
		t.Fatal(err)
	}

	raw, err := m.Snapshot(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}

	var snap struct{ Admin json.RawMessage }
	if err := json.Unmarshal(raw, &snap); err != nil || string(snap.Admin) != saved {
		t.Errorf("admin records = %s, %v; want %s", snap.Admin, err, saved)
	}

	db, err := m.GetDocumentDatabase(t.Context(), "p", "main-db")
	if err != nil || db.Etag != "e" || db.RealtimeUpdates != "REALTIME_UPDATES_MODE_ENABLED" {
		t.Errorf("restored database = %+v, %v", db, err)
	}
}

func TestCreateDocumentDatabaseConcurrent(t *testing.T) {
	const callers = 16

	m := New(config.NewOptions())
	results := make(chan error, callers)

	for range callers {
		go func() {
			_, err := m.CreateDocumentDatabase(context.Background(), "p", "main-db", object{"locationId": "eur3"})
			results <- err
		}()
	}

	created := 0

	for range callers {
		switch err := <-results; {
		case err == nil:
			created++
		case !cerrors.IsAlreadyExists(err):
			t.Error(err)
		}
	}

	if created != 1 {
		t.Errorf("%d creates succeeded, want 1", created)
	}
}
