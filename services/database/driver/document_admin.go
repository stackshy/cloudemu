package driver

import (
	"context"
	"time"
)

// AllCollectionGroups is the DocumentCollectionGroup ID that lists the indexes
// or fields of every collection group of a database.
const AllCollectionGroups = "-"

// DocumentDatabase is a named document database with its configuration. Enum
// fields hold the native name, for example "FIRESTORE_NATIVE".
type DocumentDatabase struct {
	Project             string
	ID                  string
	LocationID          string
	Type                string
	ConcurrencyMode     string
	AppEngineMode       string
	PointInTimeRecovery string
	DeleteProtection    string
	UID                 string
	Etag                string
	CreateTime          time.Time
	UpdateTime          time.Time

	// Empty when never set.
	RealtimeUpdates   string
	FirestoreAccess   string
	MongodbDataAccess string

	// Computed when the database is read.
	VersionRetention    time.Duration
	EarliestVersionTime time.Time
}

// DocumentCollectionGroup names the collections of a database that share an id.
type DocumentCollectionGroup struct {
	Project  string
	Database string
	ID       string
}

// DocumentIndex is a composite index of a collection group.
type DocumentIndex struct {
	Group      DocumentCollectionGroup
	ID         string
	QueryScope string
	APIScope   string
	Fields     []DocumentIndexField
}

// DocumentIndexField is one field of an index. Order and ArrayConfig are empty
// when the field does not set them.
type DocumentIndexField struct {
	FieldPath   string
	Order       string
	ArrayConfig string
}

// DocumentField holds the single-field index and TTL settings of a field.
type DocumentField struct {
	Group          DocumentCollectionGroup
	Path           string
	HasIndexConfig bool // false: the field inherits the settings of its database
	Indexes        []DocumentFieldIndex
	TTLEnabled     bool
}

// DocumentFieldIndex is one single-field index of a DocumentField.
type DocumentFieldIndex struct {
	QueryScope string
	Fields     []DocumentIndexField
}

// DocumentAdmin is an OPTIONAL capability, discovered by type assertion (like
// DocumentValidator): a provider that manages named document databases, their
// composite indexes and their field settings implements it. Only the Firestore
// mock does.
//
// A config is a resource as the provider's API spells it in JSON: native
// property names, and each enum by name (string) or by number (float64). A key
// that is present with a nil value differs from an absent one.
type DocumentAdmin interface {
	CreateDocumentDatabase(ctx context.Context, project, id string, config map[string]any) (*DocumentDatabase, error)
	GetDocumentDatabase(ctx context.Context, project, id string) (*DocumentDatabase, error)
	ListDocumentDatabases(ctx context.Context, project string) ([]DocumentDatabase, error)
	// DocumentDatabaseChanges returns the part of config that an update with the
	// given field mask applies: a masked property config lacks has a nil value,
	// and an empty mask selects every property of config.
	DocumentDatabaseChanges(project, id string, mask []string, config map[string]any) (map[string]any, error)
	// UpdateDocumentDatabase applies the result of DocumentDatabaseChanges.
	// empty says whether the database holds no documents.
	UpdateDocumentDatabase(
		ctx context.Context, project, id string, changes map[string]any, empty bool,
	) (*DocumentDatabase, error)
	// DeleteDocumentDatabase deletes a database with its documents, indexes and
	// field settings and returns it. An etag that is not empty must match.
	DeleteDocumentDatabase(ctx context.Context, project, id, etag string) (*DocumentDatabase, error)

	CreateDocumentIndex(ctx context.Context, group DocumentCollectionGroup, config map[string]any) (*DocumentIndex, error)
	GetDocumentIndex(ctx context.Context, group DocumentCollectionGroup, id string) (*DocumentIndex, error)
	ListDocumentIndexes(ctx context.Context, group DocumentCollectionGroup) ([]DocumentIndex, error)
	DeleteDocumentIndex(ctx context.Context, group DocumentCollectionGroup, id string) error

	// GetDocumentField returns a field that was never configured with the
	// settings it inherits.
	GetDocumentField(ctx context.Context, group DocumentCollectionGroup, path string) (*DocumentField, error)
	ListDocumentFields(ctx context.Context, group DocumentCollectionGroup) ([]DocumentField, error)
	UpdateDocumentField(
		ctx context.Context, group DocumentCollectionGroup, path string, mask []string, config map[string]any,
	) (*DocumentField, error)
}
