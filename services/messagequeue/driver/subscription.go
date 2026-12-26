package driver

import (
	"context"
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
