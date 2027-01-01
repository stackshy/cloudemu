package firestore

import (
	"encoding/json"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// twoFields are the fields of a composite index.
func twoFields() []driver.FirestoreIndexField {
	return []driver.FirestoreIndexField{{FieldPath: "a", Order: "ASCENDING"}, {FieldPath: "b", Order: "ASCENDING"}}
}

func newAdminMock() (*Mock, *config.FakeClock) {
	clock := config.NewFakeClock(time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC))

	return New(config.NewOptions(config.WithClock(clock))), clock
}

func must[T any](t *testing.T) func(T, error) T {
	t.Helper()

	return func(v T, err error) T {
		t.Helper()

		if err != nil {
			t.Fatal(err)
		}

		return v
	}
}

func TestFirestoreAdminDatabase(t *testing.T) {
	m, clock := newAdminMock()
	ctx := t.Context()
	db := must[*driver.FirestoreDatabase](t)

	made := db(m.CreateFirestoreDatabase(ctx, driver.FirestoreDatabase{Project: "p", DatabaseID: "mydb", LocationID: "nam5"}))
	if made.UID == "" || made.Etag == "" || !made.CreateTime.Equal(clock.Now()) || !made.EarliestVersion.Equal(made.CreateTime) {
		t.Errorf("created %+v", made)
	}

	if _, err := m.CreateFirestoreDatabase(ctx, driver.FirestoreDatabase{Project: "p", DatabaseID: "mydb", LocationID: "nam5"}); !cerrors.IsAlreadyExists(err) {
		t.Errorf("second create: %v, want AlreadyExists", err)
	}

	clock.Advance(30 * 24 * time.Hour)

	pitr, protected, unprotected := driver.FirestorePITREnabled, driver.FirestoreDeleteProtectionEnabled, "DELETE_PROTECTION_DISABLED"

	updated := db(m.UpdateFirestoreDatabase(ctx, "p", "mydb", driver.FirestoreDatabaseUpdate{
		PointInTimeRecovery: &pitr, DeleteProtection: &protected,
	}))
	if updated.VersionRetention != 7*24*time.Hour || !updated.EarliestVersion.Equal(clock.Now().Add(-7*24*time.Hour)) ||
		!updated.UpdateTime.Equal(clock.Now()) || updated.Etag == made.Etag || updated.UID != made.UID {
		t.Errorf("updated %+v", updated)
	}

	if _, err := m.DeleteFirestoreDatabase(ctx, "p", "mydb", made.Etag); cerrors.GetCode(err) != cerrors.FailedPrecondition {
		t.Errorf("delete with an old etag: %v", err)
	}

	if _, err := m.DeleteFirestoreDatabase(ctx, "p", "mydb", ""); cerrors.GetCode(err) != cerrors.FailedPrecondition {
		t.Errorf("delete of a protected database: %v", err)
	}

	db(m.UpdateFirestoreDatabase(ctx, "p", "mydb", driver.FirestoreDatabaseUpdate{DeleteProtection: &unprotected}))

	inC := driver.FirestoreIndex{Project: "p", Database: "mydb", CollectionGroup: "c", Fields: twoFields()}
	index := must[*driver.FirestoreIndex](t)(m.CreateFirestoreIndex(ctx, inC))
	ref := driver.FirestoreFieldRef{Project: "p", Database: "mydb", CollectionGroup: "c", FieldPath: "f"}
	must[*driver.FirestoreField](t)(m.UpdateFirestoreField(ctx, ref, driver.FirestoreFieldUpdate{SetIndexConfig: true}))

	db(m.DeleteFirestoreDatabase(ctx, "p", "mydb", ""))

	if _, err := m.GetFirestoreIndex(ctx, index.Name()); !cerrors.IsNotFound(err) {
		t.Errorf("index of a deleted database: %v, want NotFound", err)
	}

	if f, err := m.GetFirestoreField(ctx, ref); !cerrors.IsNotFound(err) {
		t.Errorf("field of a deleted database = %+v, %v; want NotFound", f, err)
	}

	db(m.CreateFirestoreDatabase(ctx, driver.FirestoreDatabase{Project: "p", DatabaseID: "mydb", LocationID: "nam5"}))

	if f, err := m.GetFirestoreField(ctx, ref); err != nil || f.HasIndexConfig {
		t.Errorf("field after the database was made again = %+v, %v; want the inherited config", f, err)
	}

	db(m.DeleteFirestoreDatabase(ctx, "p", "mydb", ""))

	if _, err := m.CreateFirestoreIndex(ctx, inC); !cerrors.IsNotFound(err) {
		t.Errorf("index in a deleted database: %v, want NotFound", err)
	}
}

func TestFirestoreAdminLists(t *testing.T) {
	m, _ := newAdminMock()
	ctx := t.Context()

	for _, p := range []string{"p", "p2"} {
		must[*driver.FirestoreDatabase](t)(m.CreateFirestoreDatabase(ctx, driver.FirestoreDatabase{Project: p, DatabaseID: "mydb", LocationID: "nam5"}))
	}

	for _, group := range []string{"c", "c2"} {
		must[*driver.FirestoreIndex](t)(m.CreateFirestoreIndex(ctx, driver.FirestoreIndex{
			Project: "p", Database: "mydb", CollectionGroup: group, Fields: twoFields(),
		}))
		must[*driver.FirestoreField](t)(m.UpdateFirestoreField(ctx,
			driver.FirestoreFieldRef{Project: "p", Database: "mydb", CollectionGroup: group, FieldPath: "f"}, driver.FirestoreFieldUpdate{}))
	}

	dbs := must[[]driver.FirestoreDatabase](t)(m.ListFirestoreDatabases(ctx, "p"))
	one := must[[]driver.FirestoreIndex](t)(m.ListFirestoreIndexes(ctx, "p", "mydb", "c"))
	all := must[[]driver.FirestoreIndex](t)(m.ListFirestoreIndexes(ctx, "p", "mydb", driver.FirestoreAllCollectionGroups))
	fields := must[[]driver.FirestoreField](t)(m.ListFirestoreFields(ctx, "p", "mydb", "c"))

	if len(dbs) != 1 || dbs[0].VersionRetention != time.Hour || len(one) != 1 || len(all) != 2 || len(fields) != 1 {
		t.Errorf("databases %+v, indexes %+v and %+v, fields %+v", dbs, one, all, fields)
	}

	if err := m.DeleteFirestoreIndex(ctx, one[0].Name()); err != nil {
		t.Fatal(err)
	}

	if err := m.DeleteFirestoreIndex(ctx, one[0].Name()); !cerrors.IsNotFound(err) {
		t.Errorf("second index delete: %v, want NotFound", err)
	}
}

// TestFirestoreAdminSnapshot: databases, indexes and fields survive a round
// trip, also from the section older versions wrote.
func TestFirestoreAdminSnapshot(t *testing.T) {
	src, clock := newAdminMock()
	ctx := t.Context()

	db := must[*driver.FirestoreDatabase](t)(src.CreateFirestoreDatabase(ctx, driver.FirestoreDatabase{
		Project: "p", DatabaseID: "mydb", LocationID: "nam5", Type: "FIRESTORE_NATIVE",
	}))
	index := must[*driver.FirestoreIndex](t)(src.CreateFirestoreIndex(ctx, driver.FirestoreIndex{
		Project: "p", Database: "mydb", CollectionGroup: "c", QueryScope: "COLLECTION",
		Fields: twoFields(),
	}))
	ttl := true
	ref := driver.FirestoreFieldRef{Project: "p", Database: "mydb", CollectionGroup: "c", FieldPath: "f"}
	field := must[*driver.FirestoreField](t)(src.UpdateFirestoreField(ctx, ref, driver.FirestoreFieldUpdate{
		SetIndexConfig: true, Indexes: []driver.FirestoreFieldIndex{{QueryScope: "COLLECTION"}}, TTLEnabled: &ttl,
	}))

	state, err := snapshottest.Take(ctx, src, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	dst := New(config.NewOptions(config.WithClock(clock)))
	if err := dst.Restore(ctx, state); err != nil {
		t.Fatal(err)
	}

	if got, err := dst.GetFirestoreDatabase(ctx, "p", "mydb"); err != nil || !reflect.DeepEqual(got, db) {
		t.Errorf("database = %+v, %v; want %+v", got, err, db)
	}

	if got, err := dst.GetFirestoreIndex(ctx, index.Name()); err != nil || !reflect.DeepEqual(got, index) {
		t.Errorf("index = %+v, %v; want %+v", got, err, index)
	}

	if got, err := dst.GetFirestoreField(ctx, ref); err != nil || !reflect.DeepEqual(got, field) {
		t.Errorf("field = %+v, %v; want %+v", got, err, field)
	}

	old := New(config.NewOptions())
	if err := old.Restore(ctx, snapshot.Segment{State: json.RawMessage(`{"databases":["p\u0000mydb"],"admin":{
		"databases":[{"project":"p","databaseId":"mydb","type":"FIRESTORE_NATIVE","uid":"u","etag":"e",
			"createTime":"2025-01-01T00:00:00Z","updateTime":"2025-01-01T00:00:00Z"}],
		"indexes":[{"project":"p","database":"mydb","collectionGroup":"c","indexId":"index-1",
			"queryScope":"COLLECTION","apiScope":"ANY_API"}],
		"fields":[{"project":"p","database":"mydb","collectionGroup":"c","fieldPath":"f","ttlEnabled":true}]}}`)}); err != nil {
		t.Fatal(err)
	}

	oldDB, dbErr := old.GetFirestoreDatabase(ctx, "p", "mydb")
	_, indexErr := old.GetFirestoreIndex(ctx, "projects/p/databases/mydb/collectionGroups/c/indexes/index-1")
	oldField, fieldErr := old.GetFirestoreField(ctx, ref)

	if dbErr != nil || indexErr != nil || fieldErr != nil || oldDB.UID != "u" || !oldField.TTLEnabled {
		t.Errorf("old snapshot: database %+v (%v), index %v, field %+v (%v)", oldDB, dbErr, indexErr, oldField, fieldErr)
	}
}

// TestFirestoreOperations: the describe function of each change names the
// database it ran in, the type and the resource.
func TestFirestoreOperations(t *testing.T) {
	m, _ := newAdminMock()
	ctx := t.Context()

	db := &driver.FirestoreDatabase{Project: "p", DatabaseID: "mydb"}
	index := &driver.FirestoreIndex{Project: "p", Database: "mydb", CollectionGroup: "c", IndexID: "i"}
	field := &driver.FirestoreField{
		FirestoreFieldRef: driver.FirestoreFieldRef{Project: "p", Database: "mydb", CollectionGroup: "c", FieldPath: "f"},
	}

	type described struct {
		start opdriver.Start
		ok    bool
	}

	update := driver.FirestoreDatabaseUpdate{}
	export := driver.FirestoreTransfer{Project: "p", Database: "mydb"}
	imported := driver.FirestoreTransfer{Project: "p", Database: "mydb", Import: true}

	of := func(s opdriver.Start, ok bool) described { return described{s, ok} }

	for _, tc := range []struct {
		got          described
		opType, name string
	}{
		{of(m.createFirestoreDatabaseOperation(ctx, *db, db)), driver.FirestoreCreateDatabase, db.Name()},
		{of(m.updateFirestoreDatabaseOperation(ctx, "p", "mydb", update, db)), driver.FirestoreUpdateDatabase, db.Name()},
		{of(m.deleteFirestoreDatabaseOperation(ctx, "p", "mydb", "", db)), driver.FirestoreDeleteDatabase, db.Name()},
		{of(m.createFirestoreIndexOperation(ctx, *index, index)), driver.FirestoreCreateIndex, index.Name()},
		{
			of(m.updateFirestoreFieldOperation(ctx, field.FirestoreFieldRef, driver.FirestoreFieldUpdate{}, field)),
			driver.FirestoreUpdateField, field.Name(),
		},
		{of(m.finishFirestoreTransferOperation(ctx, export)), driver.FirestoreExportDocuments, db.Name()},
		{of(m.finishFirestoreTransferOperation(ctx, imported)), driver.FirestoreImportDocuments, db.Name()},
	} {
		s := tc.got.start
		if !tc.got.ok || s.Type != tc.opType || s.Target != tc.name || s.Parent != db.Name() ||
			s.Service != driver.FirestoreOperationService || !strings.HasPrefix(s.Name, db.Name()+"/operations/operation-") {
			t.Errorf("%s = %+v", tc.opType, tc.got)
		}
	}
}

func TestFirestoreAdminConcurrent(t *testing.T) {
	m, _ := newAdminMock()
	ctx := t.Context()

	must[*driver.FirestoreDatabase](t)(m.CreateFirestoreDatabase(ctx, driver.FirestoreDatabase{Project: "p", DatabaseID: "mydb", LocationID: "nam5"}))

	ref := driver.FirestoreFieldRef{Project: "p", Database: "mydb", CollectionGroup: "c", FieldPath: "f"}
	ttl := true

	var wg sync.WaitGroup

	for i := range 20 {
		wg.Go(func() {
			u := driver.FirestoreFieldUpdate{TTLEnabled: &ttl}
			if i%2 == 0 {
				u = driver.FirestoreFieldUpdate{SetIndexConfig: true}
			}

			if _, err := m.UpdateFirestoreField(ctx, ref, u); err != nil {
				t.Error(err)
			}

			if _, err := snapshottest.Take(ctx, m, snapshot.Options{}); err != nil {
				t.Error(err)
			}
		})
	}

	wg.Wait()

	if f, err := m.GetFirestoreField(ctx, ref); err != nil || !f.TTLEnabled || !f.HasIndexConfig {
		t.Errorf("field = %+v, %v; want both updates", f, err)
	}
}

// TestFirestoreAdminValues checks the enum fields, their defaults and the
// address of an export.
func TestFirestoreAdminValues(t *testing.T) {
	m, _ := newAdminMock()
	ctx := t.Context()
	bad := "BAD"
	index := driver.FirestoreIndex{Project: "p", Database: driver.FirestoreDefaultDatabase, CollectionGroup: "c", Fields: twoFields()}
	ref := driver.FirestoreFieldRef{Project: "p", Database: driver.FirestoreDefaultDatabase, CollectionGroup: "c", FieldPath: "f"}

	database := must[*driver.FirestoreDatabase](t)(m.CreateFirestoreDatabase(ctx, driver.FirestoreDatabase{Project: "p", DatabaseID: "mydb", LocationID: "nam5"}))
	if database.Type != "FIRESTORE_NATIVE" || database.ConcurrencyMode != "OPTIMISTIC" || database.AppEngineMode != "DISABLED" ||
		database.PointInTimeRecovery != "POINT_IN_TIME_RECOVERY_DISABLED" || database.DeleteProtection != "DELETE_PROTECTION_DISABLED" {
		t.Errorf("defaults of a database: %+v", database)
	}

	made := must[*driver.FirestoreIndex](t)(m.CreateFirestoreIndex(ctx, index))
	if made.QueryScope != "COLLECTION" || made.APIScope != "ANY_API" {
		t.Errorf("defaults of an index: %+v", made)
	}

	for want, call := range map[string]func() error{
		`invalid value "BAD" for "type"`: func() error {
			_, err := m.CreateFirestoreDatabase(ctx, driver.FirestoreDatabase{Project: "p", DatabaseID: "newdb", LocationID: "nam5", Type: bad})
			return err
		},
		`invalid value "BAD" for "deleteProtectionState"`: func() error {
			_, err := m.UpdateFirestoreDatabase(ctx, "p", "mydb", driver.FirestoreDatabaseUpdate{DeleteProtection: &bad})
			return err
		},
		`invalid value "BAD" for "apiScope"`: func() error {
			i := index
			i.APIScope = bad
			_, err := m.CreateFirestoreIndex(ctx, i)
			return err
		},
		`invalid value "BAD" for "order"`: func() error {
			i := index
			i.Fields = []driver.FirestoreIndexField{{FieldPath: "a", Order: bad}}
			_, err := m.CreateFirestoreIndex(ctx, i)
			return err
		},
		`invalid value "BAD" for "queryScope"`: func() error {
			_, err := m.UpdateFirestoreField(ctx, ref, driver.FirestoreFieldUpdate{
				SetIndexConfig: true, Indexes: []driver.FirestoreFieldIndex{{QueryScope: bad}},
			})
			return err
		},
		"outputUriPrefix must be of the form gs://BUCKET_NAME[/PATH]": func() error {
			_, _, err := m.StartFirestoreTransfer(ctx, driver.FirestoreTransfer{Project: "p", Database: "mydb", URI: "s3://b"})
			return err
		},
		"inputUriPrefix must be of the form gs://BUCKET_NAME[/PATH]": func() error {
			_, _, err := m.StartFirestoreTransfer(ctx, driver.FirestoreTransfer{Project: "p", Database: "mydb", Import: true})
			return err
		},
	} {
		if err := call(); !cerrors.IsInvalidArgument(err) || cerrors.Message(err) != want {
			t.Errorf("got %v, want %s", err, want)
		}
	}

	bucket, prefix, err := m.StartFirestoreTransfer(ctx, driver.FirestoreTransfer{Project: "p", Database: "mydb", URI: "gs://b/a/c/"})
	if err != nil || bucket != "b" || prefix != "a/c" {
		t.Errorf("transfer to %q %q, %v", bucket, prefix, err)
	}

	if _, _, err = m.StartFirestoreTransfer(ctx, driver.FirestoreTransfer{Project: "p", Database: "none"}); !cerrors.IsNotFound(err) {
		t.Errorf("transfer of a missing database: %v, want NotFound", err)
	}
}

func TestFirestoreAdminUpdateMasks(t *testing.T) {
	m, _ := newAdminMock()
	ctx := t.Context()

	_, err := m.CreateFirestoreDatabase(ctx, driver.FirestoreDatabase{Project: "p", DatabaseID: "mydb", LocationID: "nam5"})
	if err != nil {
		t.Fatal(err)
	}

	kind, mode := "DATASTORE_MODE", "PESSIMISTIC"
	db := must[*driver.FirestoreDatabase](t)(m.UpdateFirestoreDatabase(ctx, "p", "mydb", driver.FirestoreDatabaseUpdate{
		Paths: []string{driver.FirestoreFieldConcurrency}, Type: &kind, ConcurrencyMode: &mode,
	}))

	if db.Type != driver.FirestoreTypeNative || db.ConcurrencyMode != mode {
		t.Errorf("type = %q, concurrencyMode = %q; only the masked field may change", db.Type, db.ConcurrencyMode)
	}

	ref := driver.FirestoreFieldRef{Project: "p", Database: "mydb", CollectionGroup: "g", FieldPath: "f"}
	on := true

	field := must[*driver.FirestoreField](t)(m.UpdateFirestoreField(ctx, ref, driver.FirestoreFieldUpdate{
		Paths: []string{"indexConfig"}, SetIndexConfig: true, TTLEnabled: &on,
	}))
	if field.TTLEnabled || !field.HasIndexConfig {
		t.Errorf("field = %+v; an indexConfig mask must not enable TTL", field)
	}

	field = must[*driver.FirestoreField](t)(m.UpdateFirestoreField(ctx, ref, driver.FirestoreFieldUpdate{
		Paths: []string{"ttlConfig"}, SetIndexConfig: true, ClearIndexConfig: true, TTLEnabled: &on,
	}))
	if !field.TTLEnabled || !field.HasIndexConfig {
		t.Errorf("field = %+v; a ttlConfig mask must keep the index config", field)
	}
}

// TestFirestoreAdminSameIndex checks the duplicate check against an unspecified
// density, a config written two ways and an index saved without a density.
func TestFirestoreAdminSameIndex(t *testing.T) {
	m, _ := newAdminMock()
	ctx := t.Context()

	_, err := m.CreateFirestoreDatabase(ctx, driver.FirestoreDatabase{Project: "p", DatabaseID: "mydb", LocationID: "nam5"})
	if err != nil {
		t.Fatal(err)
	}

	index := driver.FirestoreIndex{
		Project: "p", Database: "mydb", CollectionGroup: "g", Density: "DENSITY_UNSPECIFIED",
		Fields: []driver.FirestoreIndexField{{FieldPath: "v", VectorConfig: `{"dimension":3,"flat":{}}`}},
	}

	made := must[*driver.FirestoreIndex](t)(m.CreateFirestoreIndex(ctx, index))
	if made.Density != driver.FirestoreDensitySparseAll {
		t.Errorf("density = %q, want the default", made.Density)
	}

	index.Fields = []driver.FirestoreIndexField{{FieldPath: "v", VectorConfig: `{ "flat": {}, "dimension": 3 }`}}
	if _, err = m.CreateFirestoreIndex(ctx, index); cerrors.GetCode(err) != cerrors.AlreadyExists {
		t.Errorf("same config spelled differently: err = %v, want AlreadyExists", err)
	}

	// ProtoJSON also reads an int32 from a string or a number with a fraction.
	for _, config := range []string{`{"dimension":"3","flat":{}}`, `{"dimension":3.0,"flat":{}}`} {
		index.Fields = []driver.FirestoreIndexField{{FieldPath: "v", VectorConfig: config}}
		if _, err = m.CreateFirestoreIndex(ctx, index); cerrors.GetCode(err) != cerrors.AlreadyExists {
			t.Errorf("config %s: err = %v, want AlreadyExists", config, err)
		}
	}

	// An index from an older snapshot has no density.
	old := *made
	old.Density = ""
	m.admin.indexes.Set(old.Name(), old)

	if _, err = m.CreateFirestoreIndex(ctx, index); cerrors.GetCode(err) != cerrors.AlreadyExists {
		t.Errorf("index saved without density: err = %v, want AlreadyExists", err)
	}
}
