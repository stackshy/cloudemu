package firestore

import (
	"context"
	"slices"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/firestorevalue"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

// How long old document versions stay readable, without and with point-in-time
// recovery.
const (
	versionRetention     = time.Hour
	versionRetentionPITR = 7 * 24 * time.Hour
)

var _ driver.FirestoreAdmin = (*Mock)(nil)

// adminRecords are the resources of the admin API, keyed by resource name. A
// change that reads first holds Mock.mu.
type adminRecords struct {
	databases *memstore.Store[driver.FirestoreDatabase]
	indexes   *memstore.Store[driver.FirestoreIndex]
	fields    *memstore.Store[driver.FirestoreField]
}

func newAdminRecords() adminRecords {
	return adminRecords{
		databases: memstore.New[driver.FirestoreDatabase](),
		indexes:   memstore.New[driver.FirestoreIndex](),
		fields:    memstore.New[driver.FirestoreField](),
	}
}

func databaseNotFound(database string) error {
	return cerrors.Newf(cerrors.NotFound, "database %q not found", database)
}

// CreateFirestoreDatabase implements driver.FirestoreAdmin.
//
//cloudemu:operation lro
//nolint:gocritic // hugeParam: the database is a value like every other driver input.
func (m *Mock) CreateFirestoreDatabase(_ context.Context, db driver.FirestoreDatabase) (*driver.FirestoreDatabase, error) {
	if err := validateDatabaseID(db.DatabaseID); err != nil {
		return nil, err
	}

	if strings.TrimSpace(db.LocationID) == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "locationId is required")
	}

	if err := fillDatabase(&db); err != nil {
		return nil, err
	}

	now := m.opts.Clock.Now().UTC()
	db.UID, db.Etag, db.CreateTime, db.UpdateTime = idgen.UUID(), newEtag(), now, now
	db.VersionRetention, db.EarliestVersion = 0, time.Time{}

	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.admin.databases.SetIfAbsent(db.Name(), db) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "database %q already exists", db.DatabaseID)
	}

	if m.databases == nil {
		m.databases = make(map[string]bool)
	}

	m.databases[firestorevalue.DatabaseKey(db.Project, db.DatabaseID)] = true

	return m.withRetention(db), nil
}

func newEtag() string { return strings.ReplaceAll(idgen.UUID(), "-", "")[:16] }

// withRetention returns db with its version retention: a week with
// point-in-time recovery, else an hour, but not from before it was created.
//
//nolint:gocritic // hugeParam: db is the copy it returns.
func (m *Mock) withRetention(db driver.FirestoreDatabase) *driver.FirestoreDatabase {
	db.VersionRetention = versionRetention
	if db.PointInTimeRecovery == driver.FirestorePITREnabled {
		db.VersionRetention = versionRetentionPITR
	}

	db.EarliestVersion = m.opts.Clock.Now().UTC().Add(-db.VersionRetention)
	if db.EarliestVersion.Before(db.CreateTime) {
		db.EarliestVersion = db.CreateTime
	}

	return &db
}

// GetFirestoreDatabase implements driver.FirestoreAdmin.
func (m *Mock) GetFirestoreDatabase(_ context.Context, project, database string) (*driver.FirestoreDatabase, error) {
	db, ok := m.admin.databases.Get(driver.FirestoreDatabaseName(project, database))
	if !ok {
		return nil, databaseNotFound(database)
	}

	return m.withRetention(db), nil
}

// ListFirestoreDatabases implements driver.FirestoreAdmin.
func (m *Mock) ListFirestoreDatabases(_ context.Context, project string) ([]driver.FirestoreDatabase, error) {
	dbs := under(m.admin.databases, driver.FirestoreDatabaseName(project, ""))
	for i := range dbs {
		dbs[i] = *m.withRetention(dbs[i])
	}

	return dbs, nil
}

// under returns the records whose name starts with prefix, in name order.
func under[V any](s *memstore.Store[V], prefix string) []V {
	var out []V

	for _, name := range slices.Sorted(slices.Values(s.Keys())) {
		if !strings.HasPrefix(name, prefix) {
			continue
		}

		if v, ok := s.Get(name); ok {
			out = append(out, v)
		}
	}

	return out
}

// UpdateFirestoreDatabase implements driver.FirestoreAdmin.
//
//cloudemu:operation lro
//nolint:gocritic // hugeParam: the update is a value like every other driver input.
func (m *Mock) UpdateFirestoreDatabase(
	_ context.Context, project, database string, u driver.FirestoreDatabaseUpdate,
) (*driver.FirestoreDatabase, error) {
	if err := checkDatabaseUpdate(&u); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	name := driver.FirestoreDatabaseName(project, database)

	db, ok := m.admin.databases.Get(name)
	if !ok {
		return nil, databaseNotFound(database)
	}

	if u.Etag != "" && u.Etag != db.Etag {
		return nil, cerrors.Newf(cerrors.FailedPrecondition,
			"database %q etag mismatch: provided %q does not match current etag", database, u.Etag)
	}

	if u.Name != "" && u.Name != name && slices.Contains(u.Paths, maskName) {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"cannot update field %q: resource name %q must match %q", maskName, u.Name, name)
	}

	if u.Type != nil && *u.Type != db.Type && m.hasDocuments(project, database) {
		return nil, cerrors.Newf(cerrors.FailedPrecondition,
			"cannot change type of database %q from %q to %q: the database is not empty", database, db.Type, *u.Type)
	}

	before := db

	for _, f := range []struct{ to, from *string }{
		{&db.Type, u.Type},
		{&db.ConcurrencyMode, u.ConcurrencyMode},
		{&db.AppEngineMode, u.AppEngineMode},
		{&db.PointInTimeRecovery, u.PointInTimeRecovery},
		{&db.DeleteProtection, u.DeleteProtection},
		{&db.RealtimeUpdates, u.RealtimeUpdates},
		{&db.FirestoreDataAccess, u.FirestoreDataAccess},
		{&db.MongodbDataAccess, u.MongodbDataAccess},
	} {
		if f.from != nil {
			*f.to = *f.from
		}
	}

	// A patch that changes nothing, such as one of the etag only, keeps the
	// revision.
	if db != before {
		db.UpdateTime, db.Etag = m.opts.Clock.Now().UTC(), newEtag()
		m.admin.databases.Set(name, db)
	}

	return m.withRetention(db), nil
}

// DeleteFirestoreDatabase implements driver.FirestoreAdmin.
//
//cloudemu:operation lro
func (m *Mock) DeleteFirestoreDatabase(_ context.Context, project, database, etag string) (*driver.FirestoreDatabase, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	name := driver.FirestoreDatabaseName(project, database)

	db, ok := m.admin.databases.Get(name)

	switch {
	case !ok:
		return nil, databaseNotFound(database)
	case etag != "" && etag != db.Etag:
		return nil, cerrors.New(cerrors.FailedPrecondition, "etag mismatch")
	case db.DeleteProtection == driver.FirestoreDeleteProtectionEnabled:
		return nil, cerrors.Newf(cerrors.FailedPrecondition, "database %q has delete protection enabled", database)
	}

	m.admin.databases.Delete(name)

	for _, index := range under(m.admin.indexes, name+"/") {
		m.admin.indexes.Delete(index.Name())
	}

	for _, field := range under(m.admin.fields, name+"/") {
		m.admin.fields.Delete(field.Name())
	}

	m.dropDatabase(project, database)

	return m.withRetention(db), nil
}

// CreateFirestoreIndex implements driver.FirestoreAdmin.
//
//cloudemu:operation lro
//nolint:gocritic // hugeParam: the index is a value like every other driver input.
func (m *Mock) CreateFirestoreIndex(_ context.Context, index driver.FirestoreIndex) (*driver.FirestoreIndex, error) {
	if err := fillIndex(&index); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.databaseExists(index.Project, index.Database) {
		return nil, databaseNotFound(index.Database)
	}

	definition := indexDefinition(&index)
	group := driver.FirestoreDatabaseName(index.Project, index.Database) + "/collectionGroups/" + index.CollectionGroup + "/"

	for _, other := range under(m.admin.indexes, group) {
		if indexDefinition(&other) == definition {
			return nil, cerrors.Newf(cerrors.AlreadyExists, "index already exists: %s", other.Name())
		}
	}

	index.IndexID = idgen.GenerateID("index-")
	index.Fields = slices.Clone(index.Fields)
	m.admin.indexes.Set(index.Name(), index)

	return copyIndex(index), nil
}

//nolint:gocritic // hugeParam: index is the copy it returns.
func copyIndex(index driver.FirestoreIndex) *driver.FirestoreIndex {
	index.Fields = slices.Clone(index.Fields)

	return &index
}

func indexNotFound(name string) error {
	return cerrors.Newf(cerrors.NotFound, "index %q not found", name[strings.LastIndex(name, "/")+1:])
}

// GetFirestoreIndex implements driver.FirestoreAdmin.
func (m *Mock) GetFirestoreIndex(_ context.Context, name string) (*driver.FirestoreIndex, error) {
	index, ok := m.admin.indexes.Get(name)
	if !ok {
		return nil, indexNotFound(name)
	}

	return copyIndex(index), nil
}

// ListFirestoreIndexes implements driver.FirestoreAdmin.
func (m *Mock) ListFirestoreIndexes(_ context.Context, project, database, collectionGroup string) ([]driver.FirestoreIndex, error) {
	prefix := driver.FirestoreDatabaseName(project, database) + "/collectionGroups/"
	if collectionGroup != driver.FirestoreAllCollectionGroups {
		prefix += collectionGroup + "/"
	}

	out := under(m.admin.indexes, prefix)
	for i := range out {
		out[i] = *copyIndex(out[i])
	}

	return out, nil
}

// DeleteFirestoreIndex implements driver.FirestoreAdmin.
func (m *Mock) DeleteFirestoreIndex(_ context.Context, name string) error {
	if !m.admin.indexes.Delete(name) {
		return indexNotFound(name)
	}

	return nil
}

//nolint:gocritic // hugeParam: f is the copy it returns.
func copyField(f driver.FirestoreField) *driver.FirestoreField {
	f.Indexes = copyFieldIndexes(f.Indexes)

	return &f
}

func copyFieldIndexes(in []driver.FirestoreFieldIndex) []driver.FirestoreFieldIndex {
	out := slices.Clone(in)
	for i := range out {
		out[i].Fields = slices.Clone(out[i].Fields)
	}

	return out
}

// GetFirestoreField implements driver.FirestoreAdmin.
func (m *Mock) GetFirestoreField(_ context.Context, ref driver.FirestoreFieldRef) (*driver.FirestoreField, error) {
	if !m.DatabaseExists(ref.Project, ref.Database) {
		return nil, databaseNotFound(ref.Database)
	}

	f, ok := m.admin.fields.Get(ref.Name())
	if !ok {
		f.FirestoreFieldRef = ref
	}

	return copyField(f), nil
}

// ListFirestoreFields implements driver.FirestoreAdmin.
func (m *Mock) ListFirestoreFields(_ context.Context, project, database, collectionGroup string) ([]driver.FirestoreField, error) {
	prefix := driver.FirestoreDatabaseName(project, database) + "/collectionGroups/"
	if collectionGroup != driver.FirestoreAllCollectionGroups {
		prefix += collectionGroup + "/"
	}

	out := under(m.admin.fields, prefix)
	for i := range out {
		out[i] = *copyField(out[i])
	}

	return out, nil
}

// UpdateFirestoreField implements driver.FirestoreAdmin.
//
//cloudemu:operation lro
func (m *Mock) UpdateFirestoreField(
	_ context.Context, ref driver.FirestoreFieldRef, u driver.FirestoreFieldUpdate,
) (*driver.FirestoreField, error) {
	if err := checkMask(u.Paths, fieldMaskFields, fieldMaskFixed); err != nil {
		return nil, err
	}

	// A part the mask leaves out does not change.
	if len(u.Paths) > 0 {
		if !slices.Contains(u.Paths, maskIndexConfig) {
			u.SetIndexConfig, u.Indexes = false, nil
		}

		if !slices.Contains(u.Paths, maskTTLConfig) {
			u.TTLEnabled = nil
		}
	}

	indexes := copyFieldIndexes(u.Indexes)
	if err := fillFieldIndexes(indexes); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.databaseExists(ref.Project, ref.Database) {
		return nil, databaseNotFound(ref.Database)
	}

	f, ok := m.admin.fields.Get(ref.Name())
	if !ok {
		f.FirestoreFieldRef = ref
	}

	if u.SetIndexConfig {
		f.HasIndexConfig, f.Indexes = !u.ClearIndexConfig, nil
		if f.HasIndexConfig {
			f.Indexes = indexes
		}
	}

	if u.TTLEnabled != nil {
		f.TTLEnabled = *u.TTLEnabled
	}

	m.admin.fields.Set(ref.Name(), f)

	return copyField(f), nil
}

// StartFirestoreTransfer implements driver.FirestoreAdmin.
//
//nolint:gocritic // hugeParam: the transfer is a value like every other driver input.
func (m *Mock) StartFirestoreTransfer(_ context.Context, t driver.FirestoreTransfer) (bucket, prefix string, err error) {
	if !m.DatabaseExists(t.Project, t.Database) {
		return "", "", databaseNotFound(t.Database)
	}

	rest, ok := strings.CutPrefix(t.URI, "gs://")
	bucket, prefix, _ = strings.Cut(rest, "/")

	if !ok || bucket == "" {
		field := "outputUriPrefix"
		if t.Import {
			field = "inputUriPrefix"
		}

		return "", "", cerrors.Newf(cerrors.InvalidArgument, "%s must be of the form gs://BUCKET_NAME[/PATH]", field)
	}

	return bucket, strings.TrimSuffix(prefix, "/"), nil
}

// FinishFirestoreTransfer implements driver.FirestoreAdmin.
//
//cloudemu:operation lro
//nolint:gocritic // hugeParam: the transfer is a value like every other driver input.
func (m *Mock) FinishFirestoreTransfer(_ context.Context, t driver.FirestoreTransfer) error {
	if !m.DatabaseExists(t.Project, t.Database) {
		return databaseNotFound(t.Database)
	}

	return nil
}
