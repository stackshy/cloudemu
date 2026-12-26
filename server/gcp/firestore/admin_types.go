package firestore

import (
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
)

// JSON fields of the admin messages.
const (
	keyName             = "name"
	keyType             = "type"
	keyState            = "state"
	keyQueryScope       = "queryScope"
	keyOutputURI        = "outputUriPrefix"
	keyConcurrency      = "concurrencyMode"
	keyAppEngine        = "appEngineIntegrationMode"
	keyPITR             = "pointInTimeRecoveryEnablement"
	keyDeleteProtection = "deleteProtectionState"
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

	pitrEnabled  = dbdriver.FirestorePITREnabled
	pitrDisabled = "POINT_IN_TIME_RECOVERY_DISABLED"

	deleteProtectionEnabled  = dbdriver.FirestoreDeleteProtectionEnabled
	deleteProtectionDisabled = "DELETE_PROTECTION_DISABLED"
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
)

// databaseEnums are the enum fields of a Database body.
func databaseEnums(u *dbdriver.FirestoreDatabaseUpdate) []enumField {
	return []enumField{
		{keyType, dbTypeByInt, &u.Type},
		{keyConcurrency, concurrencyByInt, &u.ConcurrencyMode},
		{keyAppEngine, appEngineByInt, &u.AppEngineMode},
		{keyPITR, pitrByInt, &u.PointInTimeRecovery},
		{keyDeleteProtection, deleteProtectionByInt, &u.DeleteProtection},
	}
}

type enumField struct {
	key   string
	table map[int32]string
	dst   **string
}

// databaseConfig is the database a create body asks for, with the defaults of
// the fields it leaves out.
func databaseConfig(project, databaseID string, body map[string]any) (dbdriver.FirestoreDatabase, error) {
	set := map[string]any{}

	for key, raw := range body {
		// An *_UNSPECIFIED enum (gcloud sends them) keeps the default.
		if name, _ := raw.(string); !strings.HasSuffix(name, "_UNSPECIFIED") {
			set[key] = raw
		}
	}

	u, err := databaseUpdate(set, nil)
	if err != nil {
		return dbdriver.FirestoreDatabase{}, err
	}

	or := func(v *string, def string) string {
		if v == nil {
			return def
		}

		return *v
	}

	return dbdriver.FirestoreDatabase{
		Project: project, DatabaseID: databaseID, LocationID: stringField(body, "locationId"),
		Type:                or(u.Type, dbTypeNative),
		ConcurrencyMode:     or(u.ConcurrencyMode, concurrencyOptimistic),
		AppEngineMode:       or(u.AppEngineMode, appEngineDisabled),
		PointInTimeRecovery: or(u.PointInTimeRecovery, pitrDisabled),
		DeleteProtection:    or(u.DeleteProtection, deleteProtectionDisabled),
	}, nil
}

// databaseUpdate is the change a patch body asks for: the fields in mask, or
// every field of the body without one.
func databaseUpdate(body map[string]any, mask map[string]bool) (dbdriver.FirestoreDatabaseUpdate, error) {
	var u dbdriver.FirestoreDatabaseUpdate

	for _, f := range databaseEnums(&u) {
		if !maskWants(mask, f.key, body) {
			continue
		}

		v, err := enumValue(body[f.key], f.table, f.key)
		if err != nil {
			return u, err
		}

		*f.dst = &v
	}

	return u, nil
}

// renderDatabase builds the JSON map for a Database resource, emitting enums as
// their canonical string names.
func renderDatabase(db *dbdriver.FirestoreDatabase) map[string]any {
	return map[string]any{
		keyName:                  db.Name(),
		"uid":                    db.UID,
		keyType:                  db.Type,
		keyConcurrency:           db.ConcurrencyMode,
		keyAppEngine:             db.AppEngineMode,
		keyPITR:                  db.PointInTimeRecovery,
		keyDeleteProtection:      db.DeleteProtection,
		"locationId":             db.LocationID,
		"versionRetentionPeriod": strconv.Itoa(int(db.VersionRetention.Seconds())) + "s",
		"earliestVersionTime":    db.EarliestVersion.Format(time.RFC3339Nano),
		"createTime":             db.CreateTime.Format(time.RFC3339Nano),
		"updateTime":             db.UpdateTime.Format(time.RFC3339Nano),
		"etag":                   db.Etag,
	}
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
