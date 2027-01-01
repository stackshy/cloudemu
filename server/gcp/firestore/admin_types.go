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
	keyType             = dbdriver.FirestoreFieldType
	keyState            = "state"
	keyQueryScope       = dbdriver.FirestoreFieldQueryScope
	keyOutputURI        = "outputUriPrefix"
	keyConcurrency      = dbdriver.FirestoreFieldConcurrency
	keyAppEngine        = dbdriver.FirestoreFieldAppEngine
	keyPITR             = dbdriver.FirestoreFieldPITR
	keyDeleteProtection = dbdriver.FirestoreFieldDeleteProtection
)

// databaseEnums are the enum fields of a Database body.
func databaseEnums(u *dbdriver.FirestoreDatabaseUpdate) []enumField {
	return []enumField{
		{keyType, &u.Type},
		{keyConcurrency, &u.ConcurrencyMode},
		{keyAppEngine, &u.AppEngineMode},
		{keyPITR, &u.PointInTimeRecovery},
		{keyDeleteProtection, &u.DeleteProtection},
	}
}

type enumField struct {
	key string
	dst **string
}

// databaseConfig is the database a create body asks for.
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

	return dbdriver.FirestoreDatabase{
		Project: project, DatabaseID: databaseID, LocationID: stringField(body, "locationId"),
		Type: deref(u.Type), ConcurrencyMode: deref(u.ConcurrencyMode), AppEngineMode: deref(u.AppEngineMode),
		PointInTimeRecovery: deref(u.PointInTimeRecovery), DeleteProtection: deref(u.DeleteProtection),
	}, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}

	return *s
}

// databaseUpdate is the change a patch body asks for: the fields in mask, or
// every field of the body without one.
func databaseUpdate(body map[string]any, mask map[string]bool) (dbdriver.FirestoreDatabaseUpdate, error) {
	var u dbdriver.FirestoreDatabaseUpdate

	for _, f := range databaseEnums(&u) {
		if !maskWants(mask, f.key, body) {
			continue
		}

		v, err := enumValue(body[f.key], f.key)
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

// enumValue reads a JSON enum value, a name or a protobuf number. The driver
// checks the name.
func enumValue(raw any, field string) (string, error) {
	switch v := raw.(type) {
	case string:
		if v == "" {
			return "", cerrors.Newf(cerrors.InvalidArgument, "empty value for %q", field)
		}

		return v, nil
	case float64:
		if name, ok := dbdriver.FirestoreEnum(field)[int32(v)]; ok {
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
