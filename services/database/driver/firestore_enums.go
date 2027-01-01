package driver

// Fields of the Firestore Admin API that hold an enum, by their JSON name.
const (
	FirestoreFieldType             = "type"
	FirestoreFieldConcurrency      = "concurrencyMode"
	FirestoreFieldAppEngine        = "appEngineIntegrationMode"
	FirestoreFieldPITR             = "pointInTimeRecoveryEnablement"
	FirestoreFieldDeleteProtection = "deleteProtectionState"
	FirestoreFieldQueryScope       = "queryScope"
	FirestoreFieldAPIScope         = "apiScope"
	FirestoreFieldOrder            = "order"
	FirestoreFieldArrayConfig      = "arrayConfig"
	FirestoreFieldRealtimeUpdates  = "realtimeUpdatesMode"
	FirestoreFieldDataAccess       = "firestoreDataAccessMode"
	FirestoreFieldMongodbAccess    = "mongodbCompatibleDataAccessMode"
	FirestoreFieldDensity          = "density"
)

// Default values of a database and an index.
const (
	FirestoreTypeNative               = "FIRESTORE_NATIVE"
	FirestoreConcurrencyOptimistic    = "OPTIMISTIC"
	FirestoreAppEngineDisabled        = "DISABLED"
	FirestorePITRDisabled             = "POINT_IN_TIME_RECOVERY_DISABLED"
	FirestoreDeleteProtectionDisabled = "DELETE_PROTECTION_DISABLED"
	FirestoreScopeCollection          = "COLLECTION"
	FirestoreScopeAnyAPI              = "ANY_API"
	FirestoreAPIScopeMongoDB          = "MONGODB_COMPATIBLE_API"
	FirestoreDensitySparseAll         = "SPARSE_ALL"
)

// FirestoreEnum returns the values of an enum field by their protobuf number,
// which some clients send in place of the name.
func FirestoreEnum(field string) map[int32]string {
	switch field {
	case FirestoreFieldType:
		return map[int32]string{1: FirestoreTypeNative, 2: "DATASTORE_MODE"}
	case FirestoreFieldConcurrency:
		return map[int32]string{1: FirestoreConcurrencyOptimistic, 2: "PESSIMISTIC", 3: "OPTIMISTIC_WITH_ENTITY_GROUPS"}
	case FirestoreFieldAppEngine:
		return map[int32]string{1: "ENABLED", 2: FirestoreAppEngineDisabled}
	case FirestoreFieldPITR:
		return map[int32]string{1: FirestorePITREnabled, 2: FirestorePITRDisabled}
	case FirestoreFieldDeleteProtection:
		return map[int32]string{1: FirestoreDeleteProtectionDisabled, 2: FirestoreDeleteProtectionEnabled}
	case FirestoreFieldQueryScope:
		return map[int32]string{1: FirestoreScopeCollection, 2: "COLLECTION_GROUP", 3: "COLLECTION_RECURSIVE"}
	case FirestoreFieldAPIScope:
		return map[int32]string{0: FirestoreScopeAnyAPI, 1: "DATASTORE_MODE_API", 2: "MONGODB_COMPATIBLE_API"}
	case FirestoreFieldOrder:
		return map[int32]string{1: "ASCENDING", 2: "DESCENDING"}
	case FirestoreFieldArrayConfig:
		return map[int32]string{1: "CONTAINS"}
	case FirestoreFieldRealtimeUpdates:
		return map[int32]string{1: "REALTIME_UPDATES_MODE_ENABLED", 2: "REALTIME_UPDATES_MODE_DISABLED"}
	case FirestoreFieldDataAccess, FirestoreFieldMongodbAccess:
		return map[int32]string{1: "DATA_ACCESS_MODE_ENABLED", 2: "DATA_ACCESS_MODE_DISABLED"}
	case FirestoreFieldDensity:
		return map[int32]string{1: FirestoreDensitySparseAll, 2: "SPARSE_ANY", 3: "DENSE"}
	default:
		return nil
	}
}
