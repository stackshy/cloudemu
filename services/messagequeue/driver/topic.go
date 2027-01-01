package driver

import (
	"context"
	"encoding/json"
	"time"
)

// AzureTopicSettings are the writable properties of a Service Bus topic.
type AzureTopicSettings struct {
	Status                              string
	MaxMessageSizeInKilobytes           int64
	MaxSizeInMegabytes                  int32
	DefaultMessageTimeToLive            string
	AutoDeleteOnIdle                    string
	DuplicateDetectionHistoryTimeWindow string
	UserMetadata                        string
	RequiresDuplicateDetection          bool
	EnablePartitioning                  bool
	EnableExpress                       bool
	EnableBatchedOperations             *bool
	SupportOrdering                     bool
	// AuthorizationRules replaces the topic's SAS authorization rules when
	// non-nil; nil leaves existing rules unchanged on update.
	AuthorizationRules []AzureAuthorizationRule
}

// AzureTopic is a Service Bus topic of a namespace.
type AzureTopic struct {
	Name               string
	Settings           AzureTopicSettings
	AuthorizationRules []AzureAuthorizationRule
	SubscriptionCount  int
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

// AzureTopics is the optional Service Bus topic surface. Deleting a topic
// deletes its subscriptions and their messages.
type AzureTopics interface {
	PutTopic(ctx context.Context, ns AzureNamespaceRef, name string, in *AzureTopicSettings) (*AzureTopic, error)
	GetTopic(ctx context.Context, ns AzureNamespaceRef, name string) (*AzureTopic, error)
	ListTopics(ctx context.Context, ns AzureNamespaceRef) ([]AzureTopic, error)
	// DeleteTopic reports whether the topic existed.
	DeleteTopic(ctx context.Context, ns AzureNamespaceRef, name string) (existed bool, err error)
	// PublishToTopic sends one message to every subscription of the topic whose
	// rules it matches. It is accepted, and dropped, when none does. An empty
	// namespace searches them all. input.QueueURL is not used.
	PublishToTopic(ctx context.Context, namespace, topic string, input *SendMessageInput) error
}

// PubSubTopicSettings are the settings of a GCP Pub/Sub topic.
type PubSubTopicSettings struct {
	Labels map[string]string
	// MessageRetentionDuration is a duration such as "600s". Empty means the
	// topic keeps no message its subscriptions have acknowledged.
	MessageRetentionDuration string
	SchemaSettings           *PubSubSchemaSettings
	KMSKeyName               string
	// MessageStoragePolicy is kept as the caller sent it.
	MessageStoragePolicy json.RawMessage
	SatisfiesPZS         bool
}

// PubSubSchemaSettings binds a topic to a schema. Empty revision ids leave that
// end of the accepted range open.
type PubSubSchemaSettings struct {
	Schema          string
	Encoding        string
	FirstRevisionID string
	LastRevisionID  string
}

// The topic fields an update may name.
const (
	PubSubTopicLabels               = "labels"
	PubSubTopicMessageRetention     = "messageRetentionDuration"
	PubSubTopicSchemaSettings       = "schemaSettings"
	PubSubTopicKMSKeyName           = "kmsKeyName"
	PubSubTopicMessageStoragePolicy = "messageStoragePolicy"
)

// PubSubTopic is a GCP Pub/Sub topic.
type PubSubTopic struct {
	Project  string
	Name     string
	Settings PubSubTopicSettings
}

// PubSubMessage is one message on a topic. Its attributes are read-only once it
// is published.
type PubSubMessage struct {
	ID          string
	Data        string
	Attributes  map[string]string
	OrderingKey string
	PublishTime time.Time
	// Routed marks an event Eventarc put on a trigger's transport topic. No
	// publisher can set it.
	Routed bool
	// Depth is the delivery depth of the request that published the message.
	Depth int `json:"-"`
}

// PubSubTopicLog is a read-only part of a topic's message log: Messages[i] has
// index Base+i. An index never changes, so a subscription's cursor stays valid
// when old messages are dropped.
type PubSubTopicLog struct {
	Base     int
	Messages []PubSubMessage
	// Retention is the topic's MessageRetentionDuration.
	Retention string
}

// PubSubIAMBinding binds a role to members, under an optional condition.
type PubSubIAMBinding struct {
	Role      string
	Members   []string
	Condition json.RawMessage `json:",omitempty"`
}

// PubSubIAMPolicy is the IAM policy of a Pub/Sub resource.
type PubSubIAMPolicy struct {
	Version  int
	Bindings []PubSubIAMBinding
	Etag     string
}

// PubSubEtagMismatch is the error reason of a policy write whose etag is not
// the current one.
const PubSubEtagMismatch = "ABORTED"

// PubSubTopics is the GCP Pub/Sub topic surface. A topic is the queue of the
// same name in the request's project.
type PubSubTopics interface {
	CreateTopic(ctx context.Context, name string, settings *PubSubTopicSettings) (*PubSubTopic, error)
	GetTopic(ctx context.Context, name string) (*PubSubTopic, error)
	// UpdateTopic applies the named fields of settings.
	UpdateTopic(ctx context.Context, name string, settings *PubSubTopicSettings, fields []string) (*PubSubTopic, error)
	ListTopics(ctx context.Context) ([]PubSubTopic, error)
	DeleteTopic(ctx context.Context, name string) error
	// PublishMessages checks the messages against the topic's schema, adds them
	// to its log and delivers them to the topic's push subscriptions, triggers
	// and functions. It returns them with their ids and publish times.
	PublishMessages(ctx context.Context, topic string, msgs []PubSubMessage) (PubSubTopicLog, error)
	GetTopicIAMPolicy(ctx context.Context, name string) (*PubSubIAMPolicy, error)
	// SetTopicIAMPolicy replaces the policy. A non-empty etag must match the
	// current one, or the error has reason PubSubEtagMismatch.
	SetTopicIAMPolicy(ctx context.Context, name string, policy *PubSubIAMPolicy) (*PubSubIAMPolicy, error)
}

// PubSubTopicLogs reads and grows topic logs for the delivery of messages to
// subscriptions. A log outlives its topic, so subscriptions of a deleted topic
// drain what was published. An empty project means the default one.
type PubSubTopicLogs interface {
	TopicLog(project, topic string) PubSubTopicLog
	// AppendMessages adds messages without checks, for the services that
	// publish through a topic. It returns them with their ids.
	AppendMessages(project, topic string, msgs []PubSubMessage) PubSubTopicLog
	// PublishEvent adds a message like AppendMessages and delivers it like
	// PublishMessages.
	PublishEvent(ctx context.Context, project, topic string, msg *PubSubMessage) PubSubMessage
	// TrimTopicLog drops the messages below index before.
	TrimTopicLog(project, topic string, before int)
}
