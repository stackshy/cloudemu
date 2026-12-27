package driver

import (
	"context"
	"encoding/json"
	"time"
)

// GCPDeletedSchema is what a topic's schema settings name once the schema they
// used has been deleted.
const GCPDeletedSchema = "_deleted-schema_"

// GCPSubscription is what the rules of a Pub/Sub subscription look at.
type GCPSubscription struct {
	Name                  string // full resource name, as is Topic
	Topic                 string
	Filter                string
	EnableMessageOrdering bool
	Detached              bool
	// DeliveryConfigs counts the delivery configs that are set: push,
	// BigQuery, Cloud Storage and Bigtable.
	DeliveryConfigs int
}

// GCPRules is the part of GCPExtras that needs no stored state: the rules of
// topics and subscriptions. internal/pubsubrules implements it, for the provider
// and for a backend that exposes only MessageQueue.
type GCPRules interface {
	// CheckDelivery refuses a subscription with more than one delivery config.
	CheckDelivery(sub GCPSubscription) error
	// CheckPull refuses a pull from the subscription called name. sub is nil
	// when there is no such subscription.
	CheckPull(name string, sub *GCPSubscription) error
	// CheckSubscriptionUpdate refuses to change a field that is fixed once the
	// subscription exists. fields are the paths of the update mask. One that
	// names a fixed field with its current value changes nothing and is fine.
	CheckSubscriptionUpdate(fields []string, current, requested *GCPSubscription) error
	// CheckLabels refuses labels that break the count, key or value limits.
	CheckLabels(labels map[string]string) error
	// ParseUpdateMask splits a comma-separated field mask into lowerCamelCase
	// paths. It refuses an empty mask and a field that resource ("Topic",
	// "Subscription" or "Snapshot") does not have.
	ParseUpdateMask(resource, mask string) ([]string, error)
	// ResolveSeekTime returns where a seek to a time moves the cursor of a
	// subscription. It refuses an invalid seek, and returns nil for a seek to a
	// snapshot, which GCPSnapshots.ResolveSeek resolves.
	ResolveSeekTime(seek *GCPSeek) (*GCPSeekTarget, error)
}

// GCPExtras is the optional Pub/Sub surface beyond the cross-cloud
// MessageQueue driver: schemas, snapshots and the rules of topics and
// subscriptions, which the shared queue model has no place for.
// providers/gcp/pubsub implements it and the Pub/Sub wire handler type-asserts
// for it.
//
// Every name is resolved in the project of ctx (internal/projectctx), unless it
// is a full resource name such as "projects/{project}/schemas/{schema}".
type GCPExtras interface {
	GCPRules
	GCPSchemas
	GCPSnapshots
}

// GCPPolicy is an IAM policy (google.iam.v1.Policy).
type GCPPolicy struct {
	Version  int          `json:"version,omitempty"`
	Bindings []GCPBinding `json:"bindings,omitempty"`
	Etag     string       `json:"etag,omitempty"`
}

// GCPBinding is one role binding of a GCPPolicy.
type GCPBinding struct {
	Role      string          `json:"role"`
	Members   []string        `json:"members"`
	Condition json.RawMessage `json:"condition,omitempty"`
}

// GCPSchema is one revision of a Pub/Sub schema.
type GCPSchema struct {
	ID                 string
	Type               string
	Definition         string
	RevisionID         string
	RevisionCreateTime time.Time
}

// GCPSchemaSettings is the schema a topic checks its messages against, with the
// range of revisions it allows. An empty revision leaves that side open.
type GCPSchemaSettings struct {
	Schema          string
	Encoding        string
	FirstRevisionID string
	LastRevisionID  string
}

// GCPSchemaMessage is a message to validate against exactly one of the stored
// schema Name and the ad-hoc Schema.
type GCPSchemaMessage struct {
	Name     string
	Schema   *GCPSchema
	Message  string // base64, as sent
	Encoding string
}

// GCPSchemas is the schema part of GCPExtras.
type GCPSchemas interface {
	// ValidateSchema refuses a schema whose type or definition is invalid.
	ValidateSchema(typ, definition string) error
	// ValidateSchemaMessage refuses a message that does not conform.
	ValidateSchemaMessage(ctx context.Context, msg *GCPSchemaMessage) error

	CreateSchema(ctx context.Context, id, typ, definition string) (*GCPSchema, error)
	// GetSchema returns the current revision of a schema, or the one name
	// carries as "{schema}@{revision}".
	GetSchema(ctx context.Context, name string) (*GCPSchema, error)
	// ListSchemas returns the current revision of every schema, ordered by ID.
	ListSchemas(ctx context.Context) ([]GCPSchema, error)
	DeleteSchema(ctx context.Context, id string) error
	CommitSchema(ctx context.Context, id, typ, definition string) (*GCPSchema, error)
	// RollbackSchema commits a copy of an earlier revision.
	RollbackSchema(ctx context.Context, id, revisionID string) (*GCPSchema, error)
	// ListSchemaRevisions returns the revisions of a schema, newest first.
	ListSchemaRevisions(ctx context.Context, id string) ([]GCPSchema, error)
	// DeleteSchemaRevision deletes and returns the revision name carries as
	// "{schema}@{revision}", or else revisionID.
	DeleteSchemaRevision(ctx context.Context, name, revisionID string) (*GCPSchema, error)

	// CheckSchemaSettings refuses topic settings that name an unknown schema,
	// revision or encoding.
	CheckSchemaSettings(ctx context.Context, settings GCPSchemaSettings) error
	// TopicSchemas returns the revisions a message of a topic may conform to.
	// It is empty when the messages are not checked.
	TopicSchemas(ctx context.Context, settings GCPSchemaSettings) ([]GCPSchema, error)
	// CheckTopicMessages refuses messages that conform to none of the
	// revisions TopicSchemas returned for settings.
	CheckTopicMessages(settings GCPSchemaSettings, revisions []GCPSchema, messages [][]byte) error

	// GetSchemaPolicy returns the IAM policy of a schema, nil when none was set.
	GetSchemaPolicy(ctx context.Context, id string) (*GCPPolicy, error)
	SetSchemaPolicy(ctx context.Context, id string, policy *GCPPolicy) error
}

// GCPSnapshot is a Pub/Sub snapshot.
type GCPSnapshot struct {
	Project    string
	Name       string
	Topic      string // projects/{project}/topics/{topic}
	Labels     map[string]string
	CreateTime time.Time
	ExpireTime time.Time
}

// GCPCursor is the position of a subscription in the message log of its topic.
type GCPCursor struct {
	Topic string // projects/{project}/topics/{topic}
	// End is the length of the log when the topic was deleted, nil while the
	// topic exists.
	End   *int
	Acked map[int]bool
	// OldestUnacked is the age of the oldest message in the backlog.
	OldestUnacked time.Duration
}

// GCPSnapshotConfig describes the snapshot to create.
type GCPSnapshotConfig struct {
	Name string
	// Subscription is the name of the subscription as the request gave it.
	Subscription string
	Labels       map[string]string
	// Cursor is the position to capture, nil when there is no such
	// subscription.
	Cursor *GCPCursor
}

// GCPSnapshotUpdate changes the named Fields of a snapshot.
type GCPSnapshotUpdate struct {
	Fields     []string
	Labels     map[string]string
	ExpireTime string // RFC 3339, as sent
}

// GCPSeek is a request to move the cursor of a subscription to a time or to a
// snapshot, exactly one of which is set.
type GCPSeek struct {
	Subscription string
	Time         *string // RFC 3339, as sent
	Snapshot     *string
	// Cursor is the current position, nil when there is no such subscription.
	Cursor *GCPCursor
}

// GCPSeekTarget is where a seek goes: to the messages a snapshot had acked, or
// to Time when Acked is nil.
type GCPSeekTarget struct {
	Acked map[int]bool
	Time  time.Time
}

// GCPSnapshots is the snapshot part of GCPExtras. Expired snapshots are gone.
type GCPSnapshots interface {
	CreateSnapshot(ctx context.Context, cfg *GCPSnapshotConfig) (*GCPSnapshot, error)
	GetSnapshot(ctx context.Context, name string) (*GCPSnapshot, error)
	// ListSnapshots returns the snapshots of a project, ordered by name.
	ListSnapshots(ctx context.Context) ([]GCPSnapshot, error)
	// ListTopicSnapshots returns the snapshots of a topic, in every project,
	// ordered by project and name.
	ListTopicSnapshots(topic string) ([]GCPSnapshot, error)
	UpdateSnapshot(ctx context.Context, name string, update *GCPSnapshotUpdate) (*GCPSnapshot, error)
	DeleteSnapshot(ctx context.Context, name string) error

	// ResolveSeek returns where a seek moves the cursor of a subscription.
	ResolveSeek(ctx context.Context, seek *GCPSeek) (*GCPSeekTarget, error)
	// SnapshotsHold reports whether a snapshot of the topic still holds message
	// index of its log unacked.
	SnapshotsHold(topic string, index int) bool
	// ReleaseMessages drops messages [from, to) of a topic's log from its
	// snapshots, up to the first one a snapshot still holds unacked, and
	// returns the index it stopped at.
	ReleaseMessages(topic string, from, to int) int
	// EndTopicSnapshots marks the snapshots of a topic that was deleted when
	// its log was end messages long. A topic created again does not get them.
	EndTopicSnapshots(topic string, end int)

	// GetSnapshotPolicy returns the IAM policy of a snapshot, nil when none was
	// set.
	GetSnapshotPolicy(ctx context.Context, name string) (*GCPPolicy, error)
	SetSnapshotPolicy(ctx context.Context, name string, policy *GCPPolicy) error
}
