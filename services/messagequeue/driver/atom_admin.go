package driver

import "context"

// AzureAtomEntity is a namespace-level Service Bus entity (or discovery feed
// of immediate children) returned by GetNamespaceEntity.
type AzureAtomEntity struct {
	Queue         *AzureQueue
	Topic         *AzureTopic
	ChildQueues   []AzureQueue
	ChildTopics   []AzureTopic
	ChildPrefixes []string
}

// AzureAtomEntities provides atomic create, update, lookup and delete
// operations for the Service Bus Atom administration API, where create and
// update distinguish conflicts (409) from missing entities (404).
type AzureAtomEntities interface {
	CreateNamespaceQueue(ctx context.Context, ns AzureNamespaceRef, name string, in *AzureQueueSettings) (*AzureQueue, error)
	UpdateNamespaceQueue(ctx context.Context, ns AzureNamespaceRef, name string, in *AzureQueueSettings) (*AzureQueue, error)
	CreateTopic(ctx context.Context, ns AzureNamespaceRef, name string, in *AzureTopicSettings) (*AzureTopic, error)
	UpdateTopic(ctx context.Context, ns AzureNamespaceRef, name string, in *AzureTopicSettings) (*AzureTopic, error)
	GetNamespaceEntity(ctx context.Context, ns AzureNamespaceRef, name string) (*AzureAtomEntity, error)
	DeleteNamespaceEntity(ctx context.Context, ns AzureNamespaceRef, name string) error
	CreateSubscription(
		ctx context.Context, ns AzureNamespaceRef, topic, name string, in *AzureSubscriptionSettings,
	) (*AzureSubscription, error)
	UpdateSubscription(
		ctx context.Context, ns AzureNamespaceRef, topic, name string, in *AzureSubscriptionSettings,
	) (*AzureSubscription, error)
	DeleteNamespaceSubscription(ctx context.Context, ns AzureNamespaceRef, topic, name string) error
	CreateRule(ctx context.Context, sub *AzureSubscriptionRef, name string, in *AzureRuleSettings) (*AzureRule, error)
	UpdateRule(ctx context.Context, sub *AzureSubscriptionRef, name string, in *AzureRuleSettings) (*AzureRule, error)
	DeleteNamespaceRule(ctx context.Context, sub *AzureSubscriptionRef, name string) error
}
