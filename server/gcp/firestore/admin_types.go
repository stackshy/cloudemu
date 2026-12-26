package firestore

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// Database enum canonical names and their protobuf integer values. The Admin
// GAPIC REST client sends enums as integers ($alt=json;enum-encoding=int),
// while the discovery/Terraform client sends the string names, so requests are
// normalized through these tables and responses always emit the string name
// (which every client's protojson decoder accepts).
const (
	dbTypeNative    = "FIRESTORE_NATIVE"
	dbTypeDatastore = "DATASTORE_MODE"

	concurrencyOptimistic   = "OPTIMISTIC"
	concurrencyPessimistic  = "PESSIMISTIC"
	concurrencyOptimisticEG = "OPTIMISTIC_WITH_ENTITY_GROUPS"

	appEngineEnabled  = "ENABLED"
	appEngineDisabled = "DISABLED"

	pitrEnabled  = "POINT_IN_TIME_RECOVERY_ENABLED"
	pitrDisabled = "POINT_IN_TIME_RECOVERY_DISABLED"

	deleteProtectionEnabled  = "DELETE_PROTECTION_ENABLED"
	deleteProtectionDisabled = "DELETE_PROTECTION_DISABLED"

	realtimeUpdatesEnabled  = "REALTIME_UPDATES_MODE_ENABLED"
	realtimeUpdatesDisabled = "REALTIME_UPDATES_MODE_DISABLED"

	dataAccessEnabled  = "DATA_ACCESS_MODE_ENABLED"
	dataAccessDisabled = "DATA_ACCESS_MODE_DISABLED"
)

// JSON names of the Database, Field and Index properties, used as request body keys,
// canonical updateMask paths and response keys.
const (
	jsonName                     = "name"
	jsonUID                      = "uid"
	jsonType                     = "type"
	jsonEtag                     = "etag"
	jsonLocationID               = "locationId"
	jsonConcurrencyMode          = "concurrencyMode"
	jsonAppEngineIntegrationMode = "appEngineIntegrationMode"
	jsonPointInTimeRecovery      = "pointInTimeRecoveryEnablement"
	jsonDeleteProtectionState    = "deleteProtectionState"
	jsonRealtimeUpdatesMode      = "realtimeUpdatesMode"
	jsonFirestoreDataAccessMode  = "firestoreDataAccessMode"
	jsonMongodbDataAccessMode    = "mongodbCompatibleDataAccessMode"
	jsonVersionRetentionPeriod   = "versionRetentionPeriod"
	jsonEarliestVersionTime      = "earliestVersionTime"
	jsonCreateTime               = "createTime"
	jsonUpdateTime               = "updateTime"
	jsonIndexConfig              = "indexConfig"
	jsonTTLConfig                = "ttlConfig"
	jsonState                    = "state"
)

//nolint:gochecknoglobals // static enum lookup tables (int→name) shared by request normalization.
var (
	dbTypeByInt = map[int32]string{1: dbTypeNative, 2: dbTypeDatastore}

	concurrencyByInt = map[int32]string{
		1: concurrencyOptimistic, 2: concurrencyPessimistic, 3: concurrencyOptimisticEG,
	}

	appEngineByInt = map[int32]string{1: appEngineEnabled, 2: appEngineDisabled}

	pitrByInt = map[int32]string{1: pitrEnabled, 2: pitrDisabled}

	deleteProtectionByInt = map[int32]string{1: deleteProtectionDisabled, 2: deleteProtectionEnabled}

	realtimeUpdatesByInt = map[int32]string{1: realtimeUpdatesEnabled, 2: realtimeUpdatesDisabled}

	dataAccessByInt = map[int32]string{1: dataAccessEnabled, 2: dataAccessDisabled}
)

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

// buildDBRecord constructs a new database record from a create body, filling
// defaults for omitted fields and validating id, locationId, and enum values.
func buildDBRecord(project, databaseID string, body map[string]any) (dbRecord, error) {
	if err := validateDatabaseID(databaseID); err != nil {
		return dbRecord{}, err
	}

	locationID := strings.TrimSpace(stringField(body, jsonLocationID))
	if locationID == "" {
		return dbRecord{}, cerrors.New(cerrors.InvalidArgument, "locationId is required")
	}

	now := time.Now().UTC()

	rec := dbRecord{
		project:             project,
		databaseID:          databaseID,
		locationID:          locationID,
		dbType:              dbTypeNative,
		concurrencyMode:     concurrencyOptimistic,
		appEngineMode:       appEngineDisabled,
		pointInTimeRecovery: pitrDisabled,
		deleteProtection:    deleteProtectionDisabled,
		uid:                 uuid4(),
		createTime:          now,
		updateTime:          now,
	}

	if err := assignEnums(&rec, body); err != nil {
		return dbRecord{}, err
	}

	rec.etag = newEtag()

	return rec, nil
}

// patchDBRecord applies body (guided by mask, or all present fields when mask is
// nil) to a copy of cur and returns it. Only mutable configuration fields are
// honored; a mismatched etag, or a type change when the database is not empty,
// is rejected with FailedPrecondition.
func patchDBRecord(cur *dbRecord, body map[string]any, mask map[string]bool, empty bool) (dbRecord, error) {
	if etag := stringField(body, jsonEtag); etag != "" && etag != cur.etag {
		return dbRecord{}, cerrors.Newf(cerrors.FailedPrecondition,
			"database %q etag mismatch: provided %q does not match current etag", cur.databaseID, etag)
	}

	next := *cur

	if maskWants(mask, jsonType, body) {
		v, err := enumValue(body[jsonType], dbTypeByInt, jsonType)
		if err != nil {
			return dbRecord{}, err
		}

		if v != cur.dbType && !empty {
			return dbRecord{}, cerrors.Newf(cerrors.FailedPrecondition,
				"cannot change type of database %q from %q to %q: the database is not empty", cur.databaseID, cur.dbType, v)
		}

		next.dbType = v
	}

	if err := patchModes(&next, body, mask); err != nil {
		return dbRecord{}, err
	}

	// An etag-only mask checks the revision without changing it.
	if next == *cur {
		return next, nil
	}

	next.updateTime = time.Now().UTC()
	next.etag = newEtag()

	return next, nil
}

// patchModes applies the concurrency / delete-protection / PITR / app-engine /
// realtime-updates / data-access enum fields of a patch, keeping patchDBRecord
// within complexity limits.
func patchModes(next *dbRecord, body map[string]any, mask map[string]bool) error {
	fields := []struct {
		key   string
		table map[int32]string
		dst   *string
	}{
		{jsonConcurrencyMode, concurrencyByInt, &next.concurrencyMode},
		{jsonAppEngineIntegrationMode, appEngineByInt, &next.appEngineMode},
		{jsonPointInTimeRecovery, pitrByInt, &next.pointInTimeRecovery},
		{jsonDeleteProtectionState, deleteProtectionByInt, &next.deleteProtection},
		{jsonRealtimeUpdatesMode, realtimeUpdatesByInt, &next.realtimeUpdates},
		{jsonFirestoreDataAccessMode, dataAccessByInt, &next.firestoreAccess},
		{jsonMongodbDataAccessMode, dataAccessByInt, &next.mongodbDataAccess},
	}

	for _, f := range fields {
		if !maskWants(mask, f.key, body) {
			continue
		}

		v, err := enumValue(body[f.key], f.table, f.key)
		if err != nil {
			return err
		}

		*f.dst = v
	}

	return nil
}

// assignEnums normalizes the enum-typed create fields present in body.
func assignEnums(rec *dbRecord, body map[string]any) error {
	assignments := []struct {
		key   string
		table map[int32]string
		dst   *string
	}{
		{jsonType, dbTypeByInt, &rec.dbType},
		{jsonConcurrencyMode, concurrencyByInt, &rec.concurrencyMode},
		{jsonAppEngineIntegrationMode, appEngineByInt, &rec.appEngineMode},
		{jsonPointInTimeRecovery, pitrByInt, &rec.pointInTimeRecovery},
		{jsonDeleteProtectionState, deleteProtectionByInt, &rec.deleteProtection},
		{jsonRealtimeUpdatesMode, realtimeUpdatesByInt, &rec.realtimeUpdates},
		{jsonFirestoreDataAccessMode, dataAccessByInt, &rec.firestoreAccess},
		{jsonMongodbDataAccessMode, dataAccessByInt, &rec.mongodbDataAccess},
	}

	for _, a := range assignments {
		raw, present := body[a.key]
		// An *_UNSPECIFIED enum (gcloud sends them) keeps the default.
		if name, _ := raw.(string); !present || strings.HasSuffix(name, "_UNSPECIFIED") {
			continue
		}

		v, err := enumValue(raw, a.table, a.key)
		if err != nil {
			return err
		}

		*a.dst = v
	}

	return nil
}

// versionRetention returns the version-retention window a database reports (7
// days when point-in-time recovery is enabled, otherwise 1 hour) together with
// the earliest readable version time (now - retention, but never before the
// database was created), matching real Firestore's output-only fields.
func versionRetention(rec *dbRecord) (string, time.Time) {
	secs := retentionDisabledSeconds
	if rec.pointInTimeRecovery == pitrEnabled {
		secs = retentionEnabledSeconds
	}

	earliest := time.Now().UTC().Add(-time.Duration(secs) * time.Second)
	if earliest.Before(rec.createTime) {
		earliest = rec.createTime
	}

	return strconv.Itoa(secs) + "s", earliest
}

// renderDatabase builds the JSON map for a Database resource, emitting enums as
// their canonical string names.
func renderDatabase(rec *dbRecord) map[string]any {
	retentionPeriod, earliest := versionRetention(rec)

	out := map[string]any{
		jsonName:                     dbKey(rec.project, rec.databaseID),
		jsonUID:                      rec.uid,
		jsonType:                     rec.dbType,
		jsonConcurrencyMode:          rec.concurrencyMode,
		jsonAppEngineIntegrationMode: rec.appEngineMode,
		jsonPointInTimeRecovery:      rec.pointInTimeRecovery,
		jsonDeleteProtectionState:    rec.deleteProtection,
		jsonLocationID:               rec.locationID,
		jsonVersionRetentionPeriod:   retentionPeriod,
		jsonEarliestVersionTime:      earliest.Format(time.RFC3339Nano),
		jsonCreateTime:               rec.createTime.Format(time.RFC3339Nano),
		jsonUpdateTime:               rec.updateTime.Format(time.RFC3339Nano),
		jsonEtag:                     rec.etag,
	}

	for key, mode := range map[string]string{
		jsonRealtimeUpdatesMode:     rec.realtimeUpdates,
		jsonFirestoreDataAccessMode: rec.firestoreAccess,
		jsonMongodbDataAccessMode:   rec.mongodbDataAccess,
	} {
		if mode != "" {
			out[key] = mode
		}
	}

	return out
}

// databaseAnyResponse wraps a rendered database as a google.longrunning
// Operation response Any (adds the @type the GAPIC LRO poller needs).
func databaseAnyResponse(rec *dbRecord) map[string]any {
	out := renderDatabase(rec)
	out[keyType] = "type.googleapis.com/google.firestore.admin.v1.Database"

	return out
}

// maskWants reports whether a patch should apply key: true when the field is in
// the mask, or (absent a mask) when it is present in the body.
func maskWants(mask map[string]bool, key string, body map[string]any) bool {
	if mask != nil {
		return mask[key]
	}

	_, present := body[key]

	return present
}

// enumValue normalizes a raw JSON enum value (string name or protobuf int) to
// its canonical string name, validating it against table.
func enumValue(raw any, table map[int32]string, field string) (string, error) {
	switch v := raw.(type) {
	case string:
		if v == "" {
			return "", cerrors.Newf(cerrors.InvalidArgument, "empty value for %q", field)
		}

		for _, name := range table {
			if name == v {
				return v, nil
			}
		}

		return "", cerrors.Newf(cerrors.InvalidArgument, "invalid value %q for %q", v, field)
	case float64:
		if name, ok := table[int32(v)]; ok {
			return name, nil
		}

		return "", cerrors.Newf(cerrors.InvalidArgument, "invalid enum %v for %q", v, field)
	default:
		return "", cerrors.Newf(cerrors.InvalidArgument, "invalid type for %q", field)
	}
}

// stringField returns body[key] as a string, or "" when absent or not a string.
func stringField(body map[string]any, key string) string {
	if s, ok := body[key].(string); ok {
		return s
	}

	return ""
}

// uuid4 returns a random RFC-4122 v4 UUID string for a resource uid.
func uuid4() string {
	var b [16]byte

	if _, err := rand.Read(b[:]); err != nil {
		return "00000000-0000-4000-8000-000000000000"
	}

	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80

	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// newEtag returns a fresh opaque etag.
func newEtag() string {
	var b [8]byte

	if _, err := rand.Read(b[:]); err != nil {
		return "etag"
	}

	return hex.EncodeToString(b[:])
}
