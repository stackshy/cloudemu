package driver

import (
	"encoding/json"
	"time"
)

// CosmosOffer is the provisioned throughput of a database or container: a manual
// RU/s value, or an autoscale ceiling.
type CosmosOffer struct {
	Throughput   int32 `json:"throughput,omitempty"`
	AutoscaleMax int32 `json:"autoscaleMax,omitempty"`
	Autoscale    bool  `json:"autoscale,omitempty"`
	// UpdatedAt is when the offer was last written (the offer's _ts), stamped
	// by CosmosMeta.SetOffer.
	UpdatedAt time.Time `json:"updatedAt,omitzero"`
}

// CosmosContainerSettings holds the SQL container properties the generic table
// driver has no field for.
type CosmosContainerSettings struct {
	// DefaultTTL is nil when TTL is off, -1 when on without a default expiry.
	DefaultTTL *int32 `json:"defaultTtl,omitempty"`
	// UniqueKeys is one path list per unique key constraint.
	UniqueKeys [][]string `json:"uniqueKeys,omitempty"`
	// IndexingPolicy is kept verbatim so it reads back as written.
	IndexingPolicy map[string]any `json:"indexingPolicy,omitempty"`
	// ConflictResolutionPolicy, ComputedProperties, VectorEmbeddingPolicy,
	// FullTextPolicy and GeospatialConfig are kept verbatim so they read back
	// as sent.
	ConflictResolutionPolicy map[string]any   `json:"conflictResolutionPolicy,omitempty"`
	ComputedProperties       []map[string]any `json:"computedProperties,omitempty"`
	VectorEmbeddingPolicy    map[string]any   `json:"vectorEmbeddingPolicy,omitempty"`
	FullTextPolicy           map[string]any   `json:"fullTextPolicy,omitempty"`
	GeospatialConfig         map[string]any   `json:"geospatialConfig,omitempty"`
	// AnalyticalStorageTTL is the analytical store TTL (-1 keeps items forever).
	AnalyticalStorageTTL *int32 `json:"analyticalStorageTtl,omitempty"`
}

// CosmosMongoCollectionSettings holds the Mongo API collection properties the
// generic table driver has no field for. Indexes are kept as the JSON the
// client sent, since their shape is the ARM wire shape.
type CosmosMongoCollectionSettings struct {
	ShardKey             map[string]string `json:"shardKey,omitempty"`
	Indexes              json.RawMessage   `json:"indexes,omitempty"`
	AnalyticalStorageTTL *int32            `json:"analyticalStorageTtl,omitempty"`
}

// CosmosMeta is the Cosmos resource state beside the item tables: databases,
// throughput offers, container and collection settings, RBAC role definitions
// and assignments, and server-side scripts. Keys are account-qualified names:
// "{account}/{db}" for a database, "{account}/{db}/{coll}" for a container (a
// table).
type CosmosMeta interface {
	RegisterDatabase(key string) bool
	// DatabaseTaken is the refusal of a database that RegisterDatabase found.
	DatabaseTaken(key string) error
	// DatabaseMissing is the refusal of a database that DatabaseExists did not find.
	DatabaseMissing(key string) error
	// CheckDatabaseID and CheckContainerID refuse a missing or invalid id.
	CheckDatabaseID(id string) error
	CheckContainerID(id string) error
	// CheckResourceNames checks the id in the body of an ARM request and the
	// name in its path, which is the one stored.
	CheckResourceNames(id, name string) error
	PutDatabase(key string)
	DatabaseUpdatedAt(key string) time.Time
	DatabaseExists(key string) bool
	DeleteDatabase(key string)
	DatabaseKeys() []string

	SetOffer(key string, o CosmosOffer) CosmosOffer
	Offer(key string) (CosmosOffer, bool)
	// CheckOffer answers not found for a resource without its own throughput.
	CheckOffer(key string) error
	// CheckThroughput refuses an update that sets no throughput; o is nil when
	// the request has none.
	CheckThroughput(o *CosmosOffer) error
	OfferKeys() []string

	ContainerUpdatedAt(table string) time.Time
	SetContainerSettings(table string, c CosmosContainerSettings)
	ContainerSettings(table string) CosmosContainerSettings
	SetMongoSettings(table string, c CosmosMongoCollectionSettings)
	MongoSettings(table string) (CosmosMongoCollectionSettings, bool)
	DeleteContainer(table string)
	PurgeAccount(account string)

	PutRoleDefinition(account, accountID string, def *CosmosRoleDefinition) (CosmosRoleDefinition, bool, error)
	GetRoleDefinition(account, accountID, id string) (CosmosRoleDefinition, error)
	ListRoleDefinitions(account, accountID string) []CosmosRoleDefinition
	DeleteRoleDefinition(account, accountID, id string) error
	PutRoleAssignment(account, accountID string, ra *CosmosRoleAssignment) (CosmosRoleAssignment, bool, error)
	GetRoleAssignment(account, id string) (CosmosRoleAssignment, error)
	ListRoleAssignments(account string) []CosmosRoleAssignment
	DeleteRoleAssignment(account, id string) error

	PutScript(table string, kind CosmosScriptKind, sc *CosmosScript, mode CosmosScriptWrite) (CosmosScript, bool, error)
	// CheckScriptID refuses a replace whose body names another script.
	CheckScriptID(id, urlID string) error
	// CheckScriptResource refuses an ARM write without a script (nil) or with
	// another id than name.
	CheckScriptResource(sc *CosmosScript, name string) error
	GetScript(table string, kind CosmosScriptKind, id string) (CosmosScript, error)
	ListScripts(table string, kind CosmosScriptKind) []CosmosScript
	DeleteScript(table string, kind CosmosScriptKind, id string) error
}
