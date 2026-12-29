package driver

import (
	"context"
	"encoding/json"
	"time"
)

// EventGridNamespaces manages Azure Event Grid namespaces (the v2 resource)
// with their topics and event subscriptions.
//
// A read of an absent resource returns NotFound, and so does a write whose
// parent is absent. A delete reports whether the resource existed, because ARM
// answers the delete of an absent resource with success.
type EventGridNamespaces interface {
	// PutNamespace creates a namespace, or replaces the settings of an existing
	// one and keeps its topics and keys.
	PutNamespace(ctx context.Context, ref EventGridRef, in EventGridNamespaceInput) (ns *EventGridNamespace, created bool, err error)
	// GetNamespace returns one namespace.
	GetNamespace(ctx context.Context, ref EventGridRef) (*EventGridNamespace, error)
	// DeleteNamespace deletes a namespace with its topics.
	DeleteNamespace(ctx context.Context, ref EventGridRef) (existed bool, err error)
	// ListNamespaces returns a resource group's namespaces, or a
	// subscription's when resourceGroup is empty, ordered by name.
	ListNamespaces(ctx context.Context, subscription, resourceGroup string) ([]EventGridNamespace, error)
	// NamespaceKeys returns the shared access keys of a namespace.
	NamespaceKeys(ctx context.Context, ref EventGridRef) (*EventGridKeys, error)
	// RegenerateNamespaceKey rotates key1 or key2 and returns both keys.
	RegenerateNamespaceKey(ctx context.Context, ref EventGridRef, keyName string) (*EventGridKeys, error)

	// PutNamespaceTopic creates a topic or replaces its properties.
	PutNamespaceTopic(ctx context.Context, ns EventGridRef, topic string,
		properties json.RawMessage) (t *EventGridNamespaceChild, created bool, err error)
	// GetNamespaceTopic returns one topic.
	GetNamespaceTopic(ctx context.Context, ns EventGridRef, topic string) (*EventGridNamespaceChild, error)
	// DeleteNamespaceTopic deletes a topic with its subscriptions and events.
	DeleteNamespaceTopic(ctx context.Context, ns EventGridRef, topic string) (existed bool, err error)
	// ListNamespaceTopics returns a namespace's topics ordered by name.
	ListNamespaceTopics(ctx context.Context, ns EventGridRef) ([]EventGridNamespaceChild, error)

	// PutNamespaceSubscription creates an event subscription of a topic, or
	// replaces its properties and keeps its queue.
	PutNamespaceSubscription(ctx context.Context, ns EventGridRef, topic, name string,
		properties json.RawMessage) (es *EventGridNamespaceChild, created bool, err error)
	// GetNamespaceSubscription returns one event subscription.
	GetNamespaceSubscription(ctx context.Context, ns EventGridRef, topic, name string) (*EventGridNamespaceChild, error)
	// DeleteNamespaceSubscription deletes an event subscription with its queue.
	DeleteNamespaceSubscription(ctx context.Context, ns EventGridRef, topic, name string) (existed bool, err error)
	// ListNamespaceSubscriptions returns a topic's event subscriptions ordered
	// by name.
	ListNamespaceSubscriptions(ctx context.Context, ns EventGridRef, topic string) ([]EventGridNamespaceChild, error)
}

// EventGridNamespaceQueues is the data plane of a namespace, which addresses it
// by name alone. An absent namespace, topic or subscription returns NotFound.
type EventGridNamespaceQueues interface {
	// NamespaceKeysByName returns the keys that authorize a data-plane call.
	NamespaceKeysByName(ctx context.Context, namespace string) (*EventGridKeys, error)
	// PublishToNamespaceTopic queues events on every subscription of the topic
	// that accepts their type.
	PublishToNamespaceTopic(ctx context.Context, namespace, topic string, events []EventGridPublishedEvent) error
	// ReceiveFromNamespaceSubscription locks and returns up to maxEvents events,
	// which is 1 to 100.
	ReceiveFromNamespaceSubscription(ctx context.Context, namespace, topic, name string, maxEvents int) ([]EventGridReceivedEvent, error)
	// SettleNamespaceEvents applies one of the EventGridSettle actions to the
	// events holding the lock tokens. Tokens with no live lock come back in
	// failed. delay counts for EventGridSettleRelease only.
	SettleNamespaceEvents(ctx context.Context, namespace, topic, name, action string, tokens []string,
		delay time.Duration) (succeeded, failed []string, err error)
}

// The actions of SettleNamespaceEvents.
const (
	// EventGridSettleAcknowledge removes received events from the queue.
	EventGridSettleAcknowledge = "acknowledge"
	// EventGridSettleRelease makes received events available again.
	EventGridSettleRelease = "release"
	// EventGridSettleReject removes received events (dead-lettering is not modeled).
	EventGridSettleReject = "reject"
	// EventGridSettleRenewLock extends the lock on received events.
	EventGridSettleRenewLock = "renewLock"
)

// EventGridNamespaceInput is the settable part of a namespace. Sku, Identity
// and Properties are the caller's ARM JSON. A read adds the defaults of Event
// Grid to what the caller sent.
type EventGridNamespaceInput struct {
	Location   string
	Tags       map[string]string
	Sku        json.RawMessage
	Identity   json.RawMessage
	Properties json.RawMessage
}

// EventGridNamespace is an Azure Event Grid namespace.
type EventGridNamespace struct {
	Subscription  string
	ResourceGroup string
	Name          string
	EventGridNamespaceInput
}

// EventGridNamespaceChild is a topic of a namespace, or an event subscription
// of such a topic: a name and the caller's ARM properties.
type EventGridNamespaceChild struct {
	Name       string
	Properties json.RawMessage
}

// EventGridPublishedEvent is a CloudEvent posted to a namespace topic.
type EventGridPublishedEvent struct {
	Raw  json.RawMessage
	Type string
}

// EventGridReceivedEvent is an event handed to a receiver under a lock.
type EventGridReceivedEvent struct {
	Event         json.RawMessage
	LockToken     string
	DeliveryCount int
}
