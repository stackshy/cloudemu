package driver

import (
	"context"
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
	RequiresDuplicateDetection          bool
	EnablePartitioning                  bool
	EnableExpress                       bool
	EnableBatchedOperations             *bool
	SupportOrdering                     bool
}

// AzureTopic is a Service Bus topic of a namespace.
type AzureTopic struct {
	Name              string
	Settings          AzureTopicSettings
	SubscriptionCount int
	CreatedAt         time.Time
	UpdatedAt         time.Time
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
