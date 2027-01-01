package driver

import (
	"context"
	"time"
)

// AzureQueueSettings are the writable properties of a Service Bus queue.
// Durations are ISO 8601 strings, as Azure stores them.
type AzureQueueSettings struct {
	Status                              string
	MaxSizeInMegabytes                  int32
	MaxDeliveryCount                    int32
	MaxMessageSizeInKilobytes           int64
	LockDuration                        string
	DefaultMessageTimeToLive            string
	AutoDeleteOnIdle                    string
	DuplicateDetectionHistoryTimeWindow string
	ForwardTo                           string
	ForwardDeadLetteredTo               string
	UserMetadata                        string
	RequiresDuplicateDetection          bool
	RequiresSession                     bool
	DeadLetteringOnExpiration           bool
	EnablePartitioning                  bool
	EnableExpress                       bool
	EnableBatchedOperations             *bool
	// AuthorizationRules replaces the queue's SAS authorization rules when
	// non-nil; nil leaves existing rules unchanged on update.
	AuthorizationRules []AzureAuthorizationRule
}

// AzureMessageCounts are the live message counts of a queue or subscription.
type AzureMessageCounts struct {
	Active     int64
	DeadLetter int64
	Scheduled  int64
}

// AzureQueue is a Service Bus queue of a namespace. URL and DeadLetterURL
// address its messages and those of its $DeadLetterQueue in the MessageQueue
// methods.
type AzureQueue struct {
	Name               string
	URL                string
	DeadLetterURL      string
	Settings           AzureQueueSettings
	AuthorizationRules []AzureAuthorizationRule
	Counts             AzureMessageCounts
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

// AzureNamespaceQueues is the optional Service Bus queue surface.
type AzureNamespaceQueues interface {
	PutNamespaceQueue(ctx context.Context, ns AzureNamespaceRef, name string, in *AzureQueueSettings) (*AzureQueue, error)
	GetNamespaceQueue(ctx context.Context, ns AzureNamespaceRef, name string) (*AzureQueue, error)
	ListNamespaceQueues(ctx context.Context, ns AzureNamespaceRef) ([]AzureQueue, error)
	// DeleteNamespaceQueue reports whether the queue existed.
	DeleteNamespaceQueue(ctx context.Context, ns AzureNamespaceRef, name string) (existed bool, err error)
}
