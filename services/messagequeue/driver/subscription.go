package driver

import (
	"context"
	"encoding/json"
	"time"
)

// AzureSubscriptionSettings are the writable properties of a Service Bus topic
// subscription.
type AzureSubscriptionSettings struct {
	Status                     string
	MaxDeliveryCount           int32
	LockDuration               string
	DefaultMessageTimeToLive   string
	AutoDeleteOnIdle           string
	RequiresSession            bool
	DeadLetteringOnExpiration  bool
	DeadLetteringOnFilterError *bool
	EnableBatchedOperations    *bool
	ForwardTo                  string
	ForwardDeadLetteredTo      string
}

// AzureSubscription is a subscription of a Service Bus topic. URL and
// DeadLetterURL address its messages in the MessageQueue methods.
type AzureSubscription struct {
	Name          string
	URL           string
	DeadLetterURL string
	Settings      AzureSubscriptionSettings
	Counts        AzureMessageCounts
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// AzureSubscriptions is the optional Service Bus topic subscription surface.
type AzureSubscriptions interface {
	// PutSubscription creates or updates a subscription. A new one gets the
	// $Default rule, which matches every message.
	PutSubscription(ctx context.Context, ns AzureNamespaceRef, topic, name string, in *AzureSubscriptionSettings) (*AzureSubscription, error)
	GetSubscription(ctx context.Context, ns AzureNamespaceRef, topic, name string) (*AzureSubscription, error)
	ListSubscriptions(ctx context.Context, ns AzureNamespaceRef, topic string) ([]AzureSubscription, error)
	// DeleteSubscription reports whether the subscription existed.
	DeleteSubscription(ctx context.Context, ns AzureNamespaceRef, topic, name string) (existed bool, err error)
}

// PubSubSubscriptionSettings are the settings of a GCP Pub/Sub subscription.
// The four delivery configs are kept as the caller sent them; at most one may
// be set, and none means the subscription is pulled.
type PubSubSubscriptionSettings struct {
	// Topic is the topic's full name, or a short name in the subscription's
	// project. It reads "_deleted-topic_" once the topic is deleted.
	Topic                     string                  `json:"topic,omitempty"`
	Labels                    map[string]string       `json:"labels,omitempty"`
	AckDeadlineSeconds        int                     `json:"ackDeadlineSeconds,omitempty"`
	MessageRetentionDuration  string                  `json:"messageRetentionDuration,omitempty"`
	RetainAckedMessages       bool                    `json:"retainAckedMessages,omitempty"`
	EnableMessageOrdering     bool                    `json:"enableMessageOrdering,omitempty"`
	EnableExactlyOnceDelivery bool                    `json:"enableExactlyOnceDelivery,omitempty"`
	Detached                  bool                    `json:"detached,omitempty"`
	Filter                    string                  `json:"filter,omitempty"`
	ExpirationPolicy          *PubSubExpirationPolicy `json:"expirationPolicy,omitempty"`
	DeadLetterPolicy          *PubSubDeadLetterPolicy `json:"deadLetterPolicy,omitempty"`
	RetryPolicy               *PubSubRetryPolicy      `json:"retryPolicy,omitempty"`
	PushConfig                json.RawMessage         `json:"pushConfig,omitempty"`
	BigQueryConfig            json.RawMessage         `json:"bigqueryConfig,omitempty"`
	CloudStorageConfig        json.RawMessage         `json:"cloudStorageConfig,omitempty"`
	BigtableConfig            json.RawMessage         `json:"bigtableConfig,omitempty"`
}

// PubSubExpirationPolicy says when an idle subscription expires. An empty TTL
// means never.
type PubSubExpirationPolicy struct {
	TTL string `json:"ttl,omitempty"`
}

// PubSubDeadLetterPolicy forwards a message to another topic after that many
// failed deliveries, 5 when MaxDeliveryAttempts is 0.
type PubSubDeadLetterPolicy struct {
	DeadLetterTopic     string `json:"deadLetterTopic,omitempty"`
	MaxDeliveryAttempts int    `json:"maxDeliveryAttempts,omitempty"`
}

// PubSubRetryPolicy delays the redelivery of a message, exponentially between
// the two durations.
type PubSubRetryPolicy struct {
	MinimumBackoff string `json:"minimumBackoff,omitempty"`
	MaximumBackoff string `json:"maximumBackoff,omitempty"`
}

// The subscription fields an update may name.
const (
	PubSubSubscriptionAckDeadline         = "ackDeadlineSeconds"
	PubSubSubscriptionBigQueryConfig      = "bigqueryConfig"
	PubSubSubscriptionBigtableConfig      = "bigtableConfig"
	PubSubSubscriptionCloudStorageConfig  = "cloudStorageConfig"
	PubSubSubscriptionDeadLetterPolicy    = "deadLetterPolicy"
	PubSubSubscriptionDetached            = "detached"
	PubSubSubscriptionExactlyOnceDelivery = "enableExactlyOnceDelivery"
	PubSubSubscriptionExpirationPolicy    = "expirationPolicy"
	PubSubSubscriptionLabels              = "labels"
	PubSubSubscriptionMessageOrdering     = "enableMessageOrdering"
	PubSubSubscriptionMessageRetention    = "messageRetentionDuration"
	PubSubSubscriptionPushConfig          = "pushConfig"
	PubSubSubscriptionRetainAcked         = "retainAckedMessages"
	PubSubSubscriptionRetryPolicy         = "retryPolicy"
)

// PubSubSubscription is a GCP Pub/Sub subscription. State and
// TopicMessageRetentionDuration are set by Pub/Sub.
type PubSubSubscription struct {
	Project                       string
	Name                          string
	Settings                      PubSubSubscriptionSettings
	State                         string
	TopicMessageRetentionDuration string
}

// PubSubReceivedMessage is a message a pull handed out. DeliveryAttempt is 0
// on a subscription without a dead letter policy.
type PubSubReceivedMessage struct {
	AckID           string
	DeliveryAttempt int
	Message         PubSubMessage
}

// PubSubSubscriptions is the GCP Pub/Sub subscription surface. Names are looked
// up in the request's project.
type PubSubSubscriptions interface {
	// CreateSubscription subscribes to a topic. Only messages published from
	// then on are delivered.
	CreateSubscription(ctx context.Context, name string, settings *PubSubSubscriptionSettings) (*PubSubSubscription, error)
	GetSubscription(ctx context.Context, name string) (*PubSubSubscription, error)
	// UpdateSubscription applies the named fields of settings.
	UpdateSubscription(
		ctx context.Context, name string, settings *PubSubSubscriptionSettings, fields []string,
	) (*PubSubSubscription, error)
	ListSubscriptions(ctx context.Context) ([]PubSubSubscription, error)
	// ListTopicSubscriptions lists the subscriptions of a topic, which may be in
	// other projects.
	ListTopicSubscriptions(ctx context.Context, topic string) ([]PubSubSubscription, error)
	DeleteSubscription(ctx context.Context, name string) error
	// DetachSubscription ends the delivery of messages to a subscription.
	DetachSubscription(ctx context.Context, name string) error
	ModifyPushConfig(ctx context.Context, name string, config json.RawMessage) error
	GetSubscriptionIAMPolicy(ctx context.Context, name string) (*PubSubIAMPolicy, error)
	// SetSubscriptionIAMPolicy replaces the policy under the etag rule of
	// SetTopicIAMPolicy.
	SetSubscriptionIAMPolicy(ctx context.Context, name string, policy *PubSubIAMPolicy) (*PubSubIAMPolicy, error)

	// Pull leases up to maxMessages messages for the ack deadline.
	Pull(ctx context.Context, name string, maxMessages int) ([]PubSubReceivedMessage, error)
	// Acknowledge ends the leases the ack ids name. An id without a live lease
	// is ignored, but returned when the subscription is exactly-once.
	Acknowledge(ctx context.Context, name string, ackIDs []string) (invalid []string, err error)
	// ModifyAckDeadline restarts the leases with a new deadline. 0 returns the
	// messages for redelivery. It treats ack ids as Acknowledge does.
	ModifyAckDeadline(ctx context.Context, name string, ackIDs []string, seconds int) (invalid []string, err error)
}

// PubSubPushTarget is a subscription Pub/Sub sends messages to: a push endpoint
// or the Eventarc trigger that owns the subscription.
type PubSubPushTarget struct {
	Project  string
	Name     string
	Endpoint string
	Trigger  string
}

// PubSubTriggerLease names a message that is being delivered to a trigger. A
// lease of a state that was reset or restored since is void.
type PubSubTriggerLease struct {
	Project      string
	Subscription string
	Index        int
	Token        uint64
}

// PubSubTriggerDelivery is what the delivery of a leased message needs. Topic
// and Subscription are full names.
type PubSubTriggerDelivery struct {
	Trigger      string
	Topic        string
	Subscription string
	Message      PubSubMessage
}

// PubSubDeliveries hands messages to push endpoints and Eventarc triggers and
// records what became of them.
type PubSubDeliveries interface {
	// PushTargets lists the subscriptions the message at that index of a
	// topic's log is sent to.
	PushTargets(project, topic string, index int) []PubSubPushTarget
	// AckPushed acknowledges a message a push endpoint accepted.
	AckPushed(project, subscription string, index int)

	// AddTriggerSubscription subscribes an Eventarc trigger to a topic. Both
	// names are full names.
	AddTriggerSubscription(name, topic, trigger string) error
	TriggerSubscriptions() []PubSubPushTarget
	// LeaseTriggerMessages leases up to limit messages that are due at now. next
	// is when a message it left out is due, zero when there is none.
	LeaseTriggerMessages(project, subscription string, now time.Time, limit int) (leases []PubSubTriggerLease, next time.Time)
	// TriggerDelivery resolves a lease, or drops it when the message needs no
	// delivery any more.
	TriggerDelivery(lease PubSubTriggerLease) (*PubSubTriggerDelivery, bool)
	// SettleTriggerDelivery ends a lease. When the message was not accepted,
	// retryAt is when it is due again.
	SettleTriggerDelivery(ctx context.Context, lease PubSubTriggerLease, accepted bool) (retryAt time.Time, pending bool)
	// ReleaseTriggerLeases voids every lease.
	ReleaseTriggerLeases()
}

// PubSubCursor is what a subscription has acknowledged of its topic's log.
type PubSubCursor struct {
	TopicProject string
	Topic        string
	Acked        map[int]bool
	// OldestUnacked is the age of the oldest message in the backlog.
	OldestUnacked time.Duration
}

// PubSubCursors reads and moves the cursors of subscriptions, for snapshots and
// seeks.
type PubSubCursors interface {
	SubscriptionCursor(project, name string) (*PubSubCursor, error)
	// SeekSubscription replaces what the subscription has acknowledged.
	SeekSubscription(project, name string, acked map[int]bool) error
	// SeekSubscriptionToTime acknowledges what was published before t, and
	// returns the retained messages published since to the backlog.
	SeekSubscriptionToTime(project, name string, t time.Time) error
	// SubscriptionTopic is the topic whose log the subscription reads, also
	// after the topic is deleted.
	SubscriptionTopic(project, name string) (topicProject, topic string, ok bool)
	// NeededFrom is the first index of a topic's log that a subscription or the
	// topic's retention still needs.
	NeededFrom(project, topic string) int
}
