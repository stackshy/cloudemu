package firestore

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"regexp"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

// How long a database keeps old versions of its data, as real Firestore does:
// 7 days when point-in-time recovery is enabled, otherwise 1 hour.
const (
	retentionDisabled = time.Hour
	retentionEnabled  = 7 * 24 * time.Hour
)

// Compile-time check that Mock implements driver.DocumentAdmin.
var _ driver.DocumentAdmin = (*Mock)(nil)

// Database ID validation patterns from firestore_admin.proto.
var (
	databaseIDPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{2,61}[a-z0-9]$`)
	uuidLikeDBID      = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

// validateDatabaseID enforces the Firestore database ID rules from
// google.firestore.admin.v1.CreateDatabaseRequest: "(default)" or 4-63
// lowercase letters, digits, and hyphens starting with a letter, ending with
// a letter or digit, and not UUID-like.
func validateDatabaseID(id string) error {
	if id == defaultDatabaseID {
		return nil
	}

	if !databaseIDPattern.MatchString(id) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"databaseId %q must be %q or 4-63 lowercase letters, digits, or hyphens, "+
				"starting with a letter and ending with a letter or digit",
			id, defaultDatabaseID)
	}

	if uuidLikeDBID.MatchString(id) {
		return cerrors.Newf(cerrors.InvalidArgument, "databaseId %q must not be UUID-like", id)
	}

	return nil
}

// databaseName is the resource name of a database and its key in the store.
func databaseName(project, id string) string {
	return "projects/" + project + "/databases/" + id
}

// CreateDocumentDatabase creates a database, filling in the defaults of the
// settings config leaves out.
func (m *Mock) CreateDocumentDatabase(
	_ context.Context, project, id string, config map[string]any,
) (*driver.DocumentDatabase, error) {
	rec, err := m.newDatabase(project, id, config)
	if err != nil {
		return nil, err
	}

	if !m.databaseRecords.SetIfAbsent(databaseName(project, id), rec) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "database %q already exists", id)
	}

	m.RegisterDatabase(project, id)

	return m.readDatabase(&rec), nil
}

func (m *Mock) newDatabase(project, id string, config map[string]any) (driver.DocumentDatabase, error) {
	if err := validateDatabaseID(id); err != nil {
		return driver.DocumentDatabase{}, err
	}

	locationID := strings.TrimSpace(stringField(config, jsonLocationID))
	if locationID == "" {
		return driver.DocumentDatabase{}, cerrors.New(cerrors.InvalidArgument, "locationId is required")
	}

	now := m.opts.Clock.Now().UTC()

	rec := driver.DocumentDatabase{
		Project:             project,
		ID:                  id,
		LocationID:          locationID,
		Type:                dbTypeNative,
		ConcurrencyMode:     concurrencyOptimistic,
		AppEngineMode:       appEngineDisabled,
		PointInTimeRecovery: pitrDisabled,
		DeleteProtection:    deleteProtectionDisabled,
		UID:                 idgen.UUID(),
		CreateTime:          now,
		UpdateTime:          now,
	}

	if err := assignEnums(&rec, config); err != nil {
		return driver.DocumentDatabase{}, err
	}

	rec.Etag = newEtag()

	return rec, nil
}

// GetDocumentDatabase returns a database.
func (m *Mock) GetDocumentDatabase(_ context.Context, project, id string) (*driver.DocumentDatabase, error) {
	rec, ok := m.databaseRecords.Get(databaseName(project, id))
	if !ok {
		return nil, databaseNotFound(id)
	}

	return m.readDatabase(&rec), nil
}

// ListDocumentDatabases returns the databases of a project, sorted by id.
func (m *Mock) ListDocumentDatabases(_ context.Context, project string) ([]driver.DocumentDatabase, error) {
	var out []driver.DocumentDatabase

	records := m.databaseRecords.SortedValues()
	for i := range records {
		if records[i].Project == project {
			out = append(out, *m.readDatabase(&records[i]))
		}
	}

	return out, nil
}

// DocumentDatabaseChanges resolves the field mask of a database update.
func (*Mock) DocumentDatabaseChanges(
	project, id string, mask []string, config map[string]any,
) (map[string]any, error) {
	paths, err := parseUpdateMask(mask, databaseMaskFields, databaseMaskReadOnly, databaseMaskSupported)
	if err != nil {
		return nil, err
	}

	if paths == nil {
		return config, nil
	}

	// gcloud includes the resource name in updateMask even though it cannot change.
	// The caller already names the database, so config may leave the name out.
	if name := stringField(config, jsonName); paths[jsonName] && name != "" && name != databaseName(project, id) {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"cannot update field %q: resource name %q must match %q", jsonName, name, databaseName(project, id))
	}

	// The etag guards the update whether or not the mask names it.
	changes := map[string]any{jsonEtag: config[jsonEtag]}
	for path := range paths {
		changes[path] = config[path]
	}

	return changes, nil
}

// UpdateDocumentDatabase applies changes as a single store Update, so
// concurrent updates don't lose writes.
func (m *Mock) UpdateDocumentDatabase(
	_ context.Context, project, id string, changes map[string]any, empty bool,
) (*driver.DocumentDatabase, error) {
	var next driver.DocumentDatabase

	found, err := m.databaseRecords.Mutate(databaseName(project, id), func(cur *driver.DocumentDatabase) error {
		if err := m.changeDatabase(cur, changes, empty); err != nil {
			return err
		}

		next = *cur

		return nil
	})
	if err != nil {
		return nil, err
	}

	if !found {
		return nil, databaseNotFound(id)
	}

	return m.readDatabase(&next), nil
}

// changeDatabase applies changes to rec. A mismatched etag, or a type change
// when the database is not empty, is rejected with FailedPrecondition.
func (m *Mock) changeDatabase(rec *driver.DocumentDatabase, changes map[string]any, empty bool) error {
	if etag := stringField(changes, jsonEtag); etag != "" && etag != rec.Etag {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"database %q etag mismatch: provided %q does not match current etag", rec.ID, etag)
	}

	before := *rec

	if raw, ok := changes[jsonType]; ok {
		if err := changeDatabaseType(rec, raw, empty); err != nil {
			return err
		}
	}

	for _, s := range modeSettings(rec) {
		raw, ok := changes[s.key]
		if !ok {
			continue
		}

		v, err := enumValue(raw, s.table, s.key)
		if err != nil {
			return err
		}

		*s.dst = v
	}

	// An etag-only mask checks the revision without changing it.
	if *rec == before {
		return nil
	}

	rec.UpdateTime = m.opts.Clock.Now().UTC()
	rec.Etag = newEtag()

	return nil
}

func changeDatabaseType(rec *driver.DocumentDatabase, raw any, empty bool) error {
	v, err := enumValue(raw, dbTypeByInt, jsonType)
	if err != nil {
		return err
	}

	if v != rec.Type && !empty {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"cannot change type of database %q from %q to %q: the database is not empty", rec.ID, rec.Type, v)
	}

	rec.Type = v

	return nil
}

// DeleteDocumentDatabase deletes a database with everything in it. A database
// with delete protection enabled cannot be deleted; a supplied etag must match.
func (m *Mock) DeleteDocumentDatabase(_ context.Context, project, id, etag string) (*driver.DocumentDatabase, error) {
	var (
		deleted driver.DocumentDatabase
		refused error
	)

	found := m.databaseRecords.UpdateOrDelete(databaseName(project, id),
		func(rec driver.DocumentDatabase) (driver.DocumentDatabase, bool) {
			deleted = rec
			refused = checkDatabaseDelete(&rec, etag)

			return rec, refused != nil
		})
	if !found {
		return nil, databaseNotFound(id)
	}

	if refused != nil {
		return nil, refused
	}

	m.dropDatabaseSettings(project, id)
	m.DropDatabase(project, id)

	return m.readDatabase(&deleted), nil
}

func checkDatabaseDelete(rec *driver.DocumentDatabase, etag string) error {
	if etag != "" && etag != rec.Etag {
		return cerrors.New(cerrors.FailedPrecondition, "etag mismatch")
	}

	if rec.DeleteProtection == deleteProtectionEnabled {
		return cerrors.Newf(cerrors.FailedPrecondition, "database %q has delete protection enabled", rec.ID)
	}

	return nil
}

// dropDatabaseSettings removes the indexes and field settings of a deleted
// database, so a database recreated under the same id starts without them.
func (m *Mock) dropDatabaseSettings(project, id string) {
	prefix := databaseName(project, id) + "/"

	for _, key := range m.indexRecords.Keys() {
		if strings.HasPrefix(key, prefix) {
			m.indexRecords.Delete(key)
		}
	}

	for _, key := range m.fieldRecords.Keys() {
		if strings.HasPrefix(key, prefix) {
			m.fieldRecords.Delete(key)
		}
	}
}

func databaseNotFound(id string) error {
	return cerrors.Newf(cerrors.NotFound, "database %q not found", id)
}

// readDatabase returns a copy of rec with its output-only version times: how
// long versions are kept, and the earliest one that can be read (never before
// the database was created).
func (m *Mock) readDatabase(rec *driver.DocumentDatabase) *driver.DocumentDatabase {
	out := *rec

	out.VersionRetention = retentionDisabled
	if rec.PointInTimeRecovery == pitrEnabled {
		out.VersionRetention = retentionEnabled
	}

	out.EarliestVersionTime = m.opts.Clock.Now().UTC().Add(-out.VersionRetention)
	if out.EarliestVersionTime.Before(rec.CreateTime) {
		out.EarliestVersionTime = rec.CreateTime
	}

	return &out
}

// enumSetting binds an enum property of a database to its field in the record.
type enumSetting struct {
	key   string
	table map[int32]string
	dst   *string
}

// modeSettings lists the enum properties of rec other than its type.
func modeSettings(rec *driver.DocumentDatabase) []enumSetting {
	return []enumSetting{
		{jsonConcurrencyMode, concurrencyByInt, &rec.ConcurrencyMode},
		{jsonAppEngineIntegrationMode, appEngineByInt, &rec.AppEngineMode},
		{jsonPointInTimeRecovery, pitrByInt, &rec.PointInTimeRecovery},
		{jsonDeleteProtectionState, deleteProtectionByInt, &rec.DeleteProtection},
		{jsonRealtimeUpdatesMode, realtimeUpdatesByInt, &rec.RealtimeUpdates},
		{jsonFirestoreDataAccessMode, dataAccessByInt, &rec.FirestoreAccess},
		{jsonMongodbDataAccessMode, dataAccessByInt, &rec.MongodbDataAccess},
	}
}

// assignEnums sets the enum properties present in the config of a new database.
func assignEnums(rec *driver.DocumentDatabase, config map[string]any) error {
	settings := append([]enumSetting{{jsonType, dbTypeByInt, &rec.Type}}, modeSettings(rec)...)

	for _, s := range settings {
		raw, present := config[s.key]
		// An *_UNSPECIFIED enum (gcloud sends them) keeps the default.
		if name, _ := raw.(string); !present || strings.HasSuffix(name, "_UNSPECIFIED") {
			continue
		}

		v, err := enumValue(raw, s.table, s.key)
		if err != nil {
			return err
		}

		*s.dst = v
	}

	return nil
}

// newEtag returns a fresh opaque etag.
func newEtag() string {
	var b [8]byte

	if _, err := rand.Read(b[:]); err != nil {
		return "etag"
	}

	return hex.EncodeToString(b[:])
}
