package driver

import (
	"context"
	"time"
)

// FirestoreOperationService is the Service of the operations Firestore records.
const FirestoreOperationService = "firestore"

// The Type of a Firestore operation record.
const (
	FirestoreCreateDatabase  = "createDatabase"
	FirestoreUpdateDatabase  = "updateDatabase"
	FirestoreDeleteDatabase  = "deleteDatabase"
	FirestoreCreateIndex     = "createIndex"
	FirestoreUpdateField     = "updateField"
	FirestoreExportDocuments = "exportDocuments"
	FirestoreImportDocuments = "importDocuments"
)

// Values of a FirestoreDatabase the provider acts on.
const (
	FirestorePITREnabled             = "POINT_IN_TIME_RECOVERY_ENABLED"
	FirestoreDeleteProtectionEnabled = "DELETE_PROTECTION_ENABLED"
)

// FirestoreDefaultDatabase is the database every project has without creating it.
const FirestoreDefaultDatabase = "(default)"

// FirestoreAllCollectionGroups is the collection group that stands for all of
// them in a list.
const FirestoreAllCollectionGroups = "-"

// FirestoreDatabase is the configuration of one Firestore database. Its
// documents are tables of Database.
type FirestoreDatabase struct {
	Project             string    `json:"project"`
	DatabaseID          string    `json:"databaseId"`
	LocationID          string    `json:"locationId,omitempty"`
	Type                string    `json:"type"`
	ConcurrencyMode     string    `json:"concurrencyMode"`
	AppEngineMode       string    `json:"appEngineMode"`
	PointInTimeRecovery string    `json:"pointInTimeRecovery"`
	DeleteProtection    string    `json:"deleteProtection"`
	RealtimeUpdates     string    `json:"realtimeUpdates,omitempty"`
	FirestoreDataAccess string    `json:"firestoreDataAccess,omitempty"`
	MongodbDataAccess   string    `json:"mongodbDataAccess,omitempty"`
	UID                 string    `json:"uid"`
	Etag                string    `json:"etag"`
	CreateTime          time.Time `json:"createTime"`
	UpdateTime          time.Time `json:"updateTime"`

	// VersionRetention is how long old versions stay readable, and
	// EarliestVersion the first readable time. The provider works them out on
	// every read.
	VersionRetention time.Duration `json:"versionRetention,omitempty"`
	EarliestVersion  time.Time     `json:"earliestVersion,omitzero"`
}

// Name is the resource name, "projects/{p}/databases/{db}".
func (d *FirestoreDatabase) Name() string { return FirestoreDatabaseName(d.Project, d.DatabaseID) }

// FirestoreDatabaseName is the resource name of a database.
func FirestoreDatabaseName(project, database string) string {
	return "projects/" + project + "/databases/" + database
}

// FirestoreDatabaseUpdate changes the fields that are not nil.
type FirestoreDatabaseUpdate struct {
	// Paths are the update mask, in JSON names; empty means every field given.
	// A path that does not name a field that can change is InvalidArgument.
	Paths []string
	// Name is the resource name the request body carried. With "name" in Paths
	// it has to be the database's, when set.
	Name string
	// Etag, when set, has to be the database's current one.
	Etag                string
	RealtimeUpdates     *string
	FirestoreDataAccess *string
	MongodbDataAccess   *string

	Type                *string
	ConcurrencyMode     *string
	AppEngineMode       *string
	PointInTimeRecovery *string
	DeleteProtection    *string
}

// FirestoreIndexField is one field of an index, with an order or an array
// config.
type FirestoreIndexField struct {
	FieldPath   string `json:"fieldPath"`
	Order       string `json:"order,omitempty"`
	ArrayConfig string `json:"arrayConfig,omitempty"`
	// VectorConfig and SearchConfig are the other value modes of a field, as
	// JSON. A field sets one mode.
	VectorConfig string `json:"vectorConfig,omitempty"`
	SearchConfig string `json:"searchConfig,omitempty"`
}

// FirestoreIndex is one composite index.
type FirestoreIndex struct {
	Project         string                `json:"project"`
	Database        string                `json:"database"`
	CollectionGroup string                `json:"collectionGroup"`
	IndexID         string                `json:"indexId"`
	QueryScope      string                `json:"queryScope"`
	APIScope        string                `json:"apiScope"`
	Fields          []FirestoreIndexField `json:"fields,omitempty"`
	Density         string                `json:"density,omitempty"`
	Multikey        bool                  `json:"multikey,omitempty"`
	Unique          bool                  `json:"unique,omitempty"`
	// SearchIndexOptions is the options of a search index, as JSON.
	SearchIndexOptions string `json:"searchIndexOptions,omitempty"`
}

// Name is the resource name of the index.
func (i *FirestoreIndex) Name() string {
	return FirestoreDatabaseName(i.Project, i.Database) + "/collectionGroups/" + i.CollectionGroup + "/indexes/" + i.IndexID
}

// FirestoreFieldIndex is one single-field index of a field's configuration.
type FirestoreFieldIndex struct {
	QueryScope string                `json:"queryScope"`
	Fields     []FirestoreIndexField `json:"fields,omitempty"`
}

// FirestoreFieldRef names a field of a collection group.
type FirestoreFieldRef struct {
	Project         string `json:"project"`
	Database        string `json:"database"`
	CollectionGroup string `json:"collectionGroup"`
	FieldPath       string `json:"fieldPath"`
}

// Name is the resource name of the field.
func (f *FirestoreFieldRef) Name() string {
	return FirestoreDatabaseName(f.Project, f.Database) + "/collectionGroups/" + f.CollectionGroup + "/fields/" + f.FieldPath
}

// FirestoreField is the index and TTL configuration of a field. Without an
// index config of its own (HasIndexConfig) it inherits the database's default.
type FirestoreField struct {
	FirestoreFieldRef

	HasIndexConfig bool                  `json:"hasIndexConfig,omitempty"`
	Indexes        []FirestoreFieldIndex `json:"indexes,omitempty"`
	TTLEnabled     bool                  `json:"ttlEnabled,omitempty"`
}

// FirestoreFieldUpdate changes the parts of a field it names.
type FirestoreFieldUpdate struct {
	// Paths are the update mask, in JSON names. A path a field cannot change is
	// InvalidArgument.
	Paths []string
	// SetIndexConfig replaces the index config with Indexes, or removes it when
	// ClearIndexConfig is set too.
	SetIndexConfig   bool
	ClearIndexConfig bool
	Indexes          []FirestoreFieldIndex
	// TTLEnabled turns TTL on or off, nil leaves it.
	TTLEnabled *bool
}

// FirestoreTransfer is an export of a database to Cloud Storage or an import
// from it. URI is where the export is.
type FirestoreTransfer struct {
	Project       string   `json:"project"`
	Database      string   `json:"database"`
	Import        bool     `json:"import,omitempty"`
	URI           string   `json:"uri"`
	CollectionIDs []string `json:"collectionIds,omitempty"`
}

// FirestoreAdmin is the Firestore Admin API: databases, composite indexes and
// field configuration. Only Firestore implements it. Every change leaves a
// long-running operation, except DeleteFirestoreIndex.
type FirestoreAdmin interface {
	// CreateFirestoreDatabase stores db with its UID, etag and times, and
	// returns it. An ID in use is AlreadyExists.
	CreateFirestoreDatabase(ctx context.Context, db FirestoreDatabase) (*FirestoreDatabase, error)
	GetFirestoreDatabase(ctx context.Context, project, database string) (*FirestoreDatabase, error)
	ListFirestoreDatabases(ctx context.Context, project string) ([]FirestoreDatabase, error)
	UpdateFirestoreDatabase(ctx context.Context, project, database string, u FirestoreDatabaseUpdate) (*FirestoreDatabase, error)
	// DeleteFirestoreDatabase removes the database with its documents, indexes
	// and field configuration, and returns it. A non-empty etag must match.
	DeleteFirestoreDatabase(ctx context.Context, project, database, etag string) (*FirestoreDatabase, error)

	// CreateFirestoreIndex stores index under a new IndexID and returns it.
	CreateFirestoreIndex(ctx context.Context, index FirestoreIndex) (*FirestoreIndex, error)
	GetFirestoreIndex(ctx context.Context, name string) (*FirestoreIndex, error)
	// ListFirestoreIndexes lists the indexes of a collection group, or of every
	// group for FirestoreAllCollectionGroups.
	ListFirestoreIndexes(ctx context.Context, project, database, collectionGroup string) ([]FirestoreIndex, error)
	DeleteFirestoreIndex(ctx context.Context, name string) error

	// GetFirestoreField returns the configuration of a field, the inherited one
	// when it has none of its own. A database that does not exist is NotFound.
	GetFirestoreField(ctx context.Context, ref FirestoreFieldRef) (*FirestoreField, error)
	// ListFirestoreFields lists the configured fields of a collection group.
	ListFirestoreFields(ctx context.Context, project, database, collectionGroup string) ([]FirestoreField, error)
	UpdateFirestoreField(ctx context.Context, ref FirestoreFieldRef, u FirestoreFieldUpdate) (*FirestoreField, error)

	// StartFirestoreTransfer checks an export or import before its documents are
	// copied, and returns the bucket and object prefix of its URI.
	StartFirestoreTransfer(ctx context.Context, t FirestoreTransfer) (bucket, prefix string, err error)
	// FinishFirestoreTransfer is the last step of an export or import, after the
	// documents were copied.
	FinishFirestoreTransfer(ctx context.Context, t FirestoreTransfer) error
}
