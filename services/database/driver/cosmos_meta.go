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
	PutDatabase(key string)
	DatabaseUpdatedAt(key string) time.Time
	DatabaseExists(key string) bool
	DeleteDatabase(key string)
	DatabaseKeys() []string

	SetOffer(key string, o CosmosOffer) CosmosOffer
	Offer(key string) (CosmosOffer, bool)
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
	GetScript(table string, kind CosmosScriptKind, id string) (CosmosScript, error)
	ListScripts(table string, kind CosmosScriptKind) []CosmosScript
	DeleteScript(table string, kind CosmosScriptKind, id string) error
}
