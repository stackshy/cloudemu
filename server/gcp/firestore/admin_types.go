package firestore

import (
	"strconv"
	"time"

	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
)

// JSON names of the Database, Field and Index properties in responses.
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
	jsonQueryScope               = "queryScope"
	jsonFields                   = "fields"
)

// renderDatabase builds the JSON map for a Database resource, emitting enums as
// their canonical string names.
func renderDatabase(rec *dbdriver.DocumentDatabase) map[string]any {
	out := map[string]any{
		jsonName:                     dbName(rec.Project, rec.ID),
		jsonUID:                      rec.UID,
		jsonType:                     rec.Type,
		jsonConcurrencyMode:          rec.ConcurrencyMode,
		jsonAppEngineIntegrationMode: rec.AppEngineMode,
		jsonPointInTimeRecovery:      rec.PointInTimeRecovery,
		jsonDeleteProtectionState:    rec.DeleteProtection,
		jsonLocationID:               rec.LocationID,
		jsonVersionRetentionPeriod:   strconv.Itoa(int(rec.VersionRetention.Seconds())) + "s",
		jsonEarliestVersionTime:      rec.EarliestVersionTime.Format(time.RFC3339Nano),
		jsonCreateTime:               rec.CreateTime.Format(time.RFC3339Nano),
		jsonUpdateTime:               rec.UpdateTime.Format(time.RFC3339Nano),
		jsonEtag:                     rec.Etag,
	}

	for key, mode := range map[string]string{
		jsonRealtimeUpdatesMode:     rec.RealtimeUpdates,
		jsonFirestoreDataAccessMode: rec.FirestoreAccess,
		jsonMongodbDataAccessMode:   rec.MongodbDataAccess,
	} {
		if mode != "" {
			out[key] = mode
		}
	}

	return out
}

// databaseAnyResponse wraps a rendered database as a google.longrunning
// Operation response Any (adds the @type the GAPIC LRO poller needs).
func databaseAnyResponse(rec *dbdriver.DocumentDatabase) map[string]any {
	out := renderDatabase(rec)
	out[keyType] = "type.googleapis.com/google.firestore.admin.v1.Database"

	return out
}

// stringField returns body[key] as a string, or "" when absent or not a string.
func stringField(body map[string]any, key string) string {
	if s, ok := body[key].(string); ok {
		return s
	}

	return ""
}
