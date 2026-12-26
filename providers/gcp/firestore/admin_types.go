package firestore

import (
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

// Database enum canonical names and their protobuf integer values. The Admin
// GAPIC REST client sends enums as integers ($alt=json;enum-encoding=int),
// while the discovery/Terraform client sends the string names, so a config is
// normalized through these tables and records hold the string name.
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

// JSON names of the Database and Field properties, used as config keys and
// canonical updateMask paths.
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

const (
	databaseMaskSupported = "name, type, concurrencyMode, appEngineIntegrationMode, pointInTimeRecoveryEnablement, " +
		"deleteProtectionState, realtimeUpdatesMode, firestoreDataAccessMode, mongodbCompatibleDataAccessMode, etag"
	fieldMaskSupported = "indexConfig, ttlConfig"

	maskReasonOutputOnly = "output-only"
	maskReasonImmutable  = "immutable"
	maskReasonIdentifier = "resource name cannot be changed"
)

//nolint:gochecknoglobals // static updateMask lookup tables mapping camelCase and snake_case paths to canonical camelCase.
var (
	databaseMaskFields = map[string]string{
		jsonName:                              jsonName,
		jsonType:                              jsonType,
		jsonConcurrencyMode:                   jsonConcurrencyMode,
		"concurrency_mode":                    jsonConcurrencyMode,
		jsonAppEngineIntegrationMode:          jsonAppEngineIntegrationMode,
		"app_engine_integration_mode":         jsonAppEngineIntegrationMode,
		jsonPointInTimeRecovery:               jsonPointInTimeRecovery,
		"point_in_time_recovery_enablement":   jsonPointInTimeRecovery,
		jsonDeleteProtectionState:             jsonDeleteProtectionState,
		"delete_protection_state":             jsonDeleteProtectionState,
		jsonRealtimeUpdatesMode:               jsonRealtimeUpdatesMode,
		"realtime_updates_mode":               jsonRealtimeUpdatesMode,
		jsonFirestoreDataAccessMode:           jsonFirestoreDataAccessMode,
		"firestore_data_access_mode":          jsonFirestoreDataAccessMode,
		jsonMongodbDataAccessMode:             jsonMongodbDataAccessMode,
		"mongodb_compatible_data_access_mode": jsonMongodbDataAccessMode,
		jsonEtag:                              jsonEtag,
	}

	// Known Database schema fields that cannot be updated via databases.patch.
	// cmekConfig is fixed at creation: "You can't enable CMEK on existing
	// databases" (https://cloud.google.com/firestore/native/docs/cmek).
	databaseMaskReadOnly = map[string]string{
		jsonLocationID:             maskReasonImmutable,
		"location_id":              maskReasonImmutable,
		"databaseEdition":          maskReasonImmutable,
		"database_edition":         maskReasonImmutable,
		"tags":                     maskReasonImmutable,
		"cmekConfig":               maskReasonImmutable,
		"cmek_config":              maskReasonImmutable,
		jsonUID:                    maskReasonOutputOnly,
		jsonCreateTime:             maskReasonOutputOnly,
		"create_time":              maskReasonOutputOnly,
		jsonUpdateTime:             maskReasonOutputOnly,
		"update_time":              maskReasonOutputOnly,
		"deleteTime":               maskReasonOutputOnly,
		"delete_time":              maskReasonOutputOnly,
		jsonVersionRetentionPeriod: maskReasonOutputOnly,
		"version_retention_period": maskReasonOutputOnly,
		jsonEarliestVersionTime:    maskReasonOutputOnly,
		"earliest_version_time":    maskReasonOutputOnly,
		"keyPrefix":                maskReasonOutputOnly,
		"key_prefix":               maskReasonOutputOnly,
		"previousId":               maskReasonOutputOnly,
		"previous_id":              maskReasonOutputOnly,
		"sourceInfo":               maskReasonOutputOnly,
		"source_info":              maskReasonOutputOnly,
		"freeTier":                 maskReasonOutputOnly,
		"free_tier":                maskReasonOutputOnly,
	}

	fieldMaskFields = map[string]string{
		jsonIndexConfig: jsonIndexConfig,
		"index_config":  jsonIndexConfig,
		jsonTTLConfig:   jsonTTLConfig,
		"ttl_config":    jsonTTLConfig,
	}

	fieldMaskReadOnly = map[string]string{
		jsonName: maskReasonIdentifier,
	}
)

// parseUpdateMask parses updateMask query values (comma-separated or repeated)
// against allowed field names (camelCase and snake_case), normalizing each to
// its canonical camelCase name. An empty mask returns nil, which patch treats
// as "apply every supported field present in the body". Known output-only or
// immutable paths fail with InvalidArgument explaining why they cannot be
// updated; unknown paths fail with InvalidArgument as invalid per
// google.protobuf.FieldMask rules.
func parseUpdateMask(values []string, allowed, readOnly map[string]string, supported string) (map[string]bool, error) {
	var out map[string]bool

	for _, raw := range values {
		for _, f := range strings.Split(raw, ",") {
			f = strings.TrimSpace(f)
			if f == "" {
				continue
			}

			canonical, err := resolveMaskField(f, allowed, readOnly, supported)
			if err != nil {
				return nil, err
			}

			if out == nil {
				out = map[string]bool{}
			}

			out[canonical] = true
		}
	}

	return out, nil
}

// resolveMaskField maps one updateMask path to its canonical name, returning a
// descriptive InvalidArgument error for known non-updatable schema fields or an
// invalid-path error for unknown ones.
func resolveMaskField(field string, allowed, readOnly map[string]string, supported string) (string, error) {
	if canonical, ok := allowed[field]; ok {
		return canonical, nil
	}

	// A nested path (cmekConfig.kmsKeyName) is as fixed as the field that holds it.
	root, _, _ := strings.Cut(field, ".")
	if reason, ok := readOnly[root]; ok {
		return "", cerrors.Newf(cerrors.InvalidArgument,
			"cannot update field %q: %s; supported paths: %s", field, reason, supported)
	}

	return "", cerrors.Newf(cerrors.InvalidArgument,
		"invalid updateMask path %q; supported paths: %s", field, supported)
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

// adminSnapshot is the serialized databases, indexes and field settings.
type adminSnapshot struct {
	Databases []databaseState `json:"databases,omitempty"`
	Indexes   []indexState    `json:"indexes,omitempty"`
	Fields    []fieldState    `json:"fields,omitempty"`
}

type databaseState struct {
	Project             string    `json:"project"`
	DatabaseID          string    `json:"databaseId"`
	LocationID          string    `json:"locationId,omitempty"`
	Type                string    `json:"type"`
	ConcurrencyMode     string    `json:"concurrencyMode"`
	AppEngineMode       string    `json:"appEngineMode"`
	PointInTimeRecovery string    `json:"pointInTimeRecovery"`
	DeleteProtection    string    `json:"deleteProtection"`
	UID                 string    `json:"uid"`
	Etag                string    `json:"etag"`
	CreateTime          time.Time `json:"createTime"`
	UpdateTime          time.Time `json:"updateTime"`
	RealtimeUpdates     string    `json:"realtimeUpdates,omitempty"`
	FirestoreAccess     string    `json:"firestoreAccess,omitempty"`
	MongodbDataAccess   string    `json:"mongodbDataAccess,omitempty"`
}

type indexFieldState struct {
	FieldPath   string `json:"fieldPath"`
	Order       string `json:"order,omitempty"`
	ArrayConfig string `json:"arrayConfig,omitempty"`
}

type indexState struct {
	Project    string            `json:"project"`
	Database   string            `json:"database"`
	CollGroup  string            `json:"collectionGroup"`
	IndexID    string            `json:"indexId"`
	QueryScope string            `json:"queryScope"`
	APIScope   string            `json:"apiScope"`
	Fields     []indexFieldState `json:"fields,omitempty"`
}

type fieldIndexState struct {
	QueryScope string            `json:"queryScope"`
	Fields     []indexFieldState `json:"fields,omitempty"`
}

type fieldState struct {
	Project        string            `json:"project"`
	Database       string            `json:"database"`
	CollGroup      string            `json:"collectionGroup"`
	FieldPath      string            `json:"fieldPath"`
	HasIndexConfig bool              `json:"hasIndexConfig,omitempty"`
	Indexes        []fieldIndexState `json:"indexes,omitempty"`
	TTLEnabled     bool              `json:"ttlEnabled,omitempty"`
}

func indexFieldStates(in []driver.DocumentIndexField) []indexFieldState {
	out := make([]indexFieldState, len(in))
	for i, f := range in {
		out[i] = indexFieldState(f)
	}

	return out
}

func indexFieldRecords(in []indexFieldState) []driver.DocumentIndexField {
	out := make([]driver.DocumentIndexField, len(in))
	for i, f := range in {
		out[i] = driver.DocumentIndexField(f)
	}

	return out
}

// exportAdmin returns the databases, indexes and field settings for a snapshot.
func (m *Mock) exportAdmin() adminSnapshot {
	var snap adminSnapshot

	databases := m.databaseRecords.SortedValues()
	for i := range databases {
		r := &databases[i]
		snap.Databases = append(snap.Databases, databaseState{
			r.Project, r.ID, r.LocationID, r.Type, r.ConcurrencyMode, r.AppEngineMode,
			r.PointInTimeRecovery, r.DeleteProtection, r.UID, r.Etag, r.CreateTime, r.UpdateTime,
			r.RealtimeUpdates, r.FirestoreAccess, r.MongodbDataAccess,
		})
	}

	indexes := m.indexRecords.SortedValues()
	for i := range indexes {
		r := &indexes[i]
		snap.Indexes = append(snap.Indexes, indexState{
			r.Group.Project, r.Group.Database, r.Group.ID, r.ID, r.QueryScope, r.APIScope, indexFieldStates(r.Fields),
		})
	}

	fields := m.fieldRecords.SortedValues()
	for i := range fields {
		r := &fields[i]

		indexes := make([]fieldIndexState, len(r.Indexes))
		for j, ix := range r.Indexes {
			indexes[j] = fieldIndexState{ix.QueryScope, indexFieldStates(ix.Fields)}
		}

		snap.Fields = append(snap.Fields, fieldState{
			r.Group.Project, r.Group.Database, r.Group.ID, r.Path, r.HasIndexConfig, indexes, r.TTLEnabled,
		})
	}

	return snap
}

// importAdmin restores what exportAdmin saved.
func (m *Mock) importAdmin(snap *adminSnapshot) {
	for i := range snap.Databases {
		s := &snap.Databases[i]
		m.databaseRecords.Set(databaseName(s.Project, s.DatabaseID), driver.DocumentDatabase{
			Project: s.Project, ID: s.DatabaseID, LocationID: s.LocationID, Type: s.Type,
			ConcurrencyMode: s.ConcurrencyMode, AppEngineMode: s.AppEngineMode,
			PointInTimeRecovery: s.PointInTimeRecovery, DeleteProtection: s.DeleteProtection,
			UID: s.UID, Etag: s.Etag, CreateTime: s.CreateTime, UpdateTime: s.UpdateTime,
			RealtimeUpdates: s.RealtimeUpdates, FirestoreAccess: s.FirestoreAccess, MongodbDataAccess: s.MongodbDataAccess,
		})
	}

	for i := range snap.Indexes {
		s := &snap.Indexes[i]
		group := driver.DocumentCollectionGroup{Project: s.Project, Database: s.Database, ID: s.CollGroup}

		m.indexRecords.Set(indexName(group, s.IndexID), driver.DocumentIndex{
			Group: group, ID: s.IndexID, QueryScope: s.QueryScope, APIScope: s.APIScope, Fields: indexFieldRecords(s.Fields),
		})
	}

	for i := range snap.Fields {
		s := &snap.Fields[i]
		group := driver.DocumentCollectionGroup{Project: s.Project, Database: s.Database, ID: s.CollGroup}

		indexes := make([]driver.DocumentFieldIndex, len(s.Indexes))
		for j, ix := range s.Indexes {
			indexes[j] = driver.DocumentFieldIndex{QueryScope: ix.QueryScope, Fields: indexFieldRecords(ix.Fields)}
		}

		m.fieldRecords.Set(fieldName(group, s.FieldPath), driver.DocumentField{
			Group: group, Path: s.FieldPath, HasIndexConfig: s.HasIndexConfig, Indexes: indexes, TTLEnabled: s.TTLEnabled,
		})
	}
}
