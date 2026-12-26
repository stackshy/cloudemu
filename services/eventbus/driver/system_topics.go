package driver

import (
	"context"
	"encoding/json"
)

// EventGridSystemTopics manages Azure Event Grid system topics, which stand for
// an Azure resource that emits events, and their event subscriptions. They are
// an Azure-only concept, consumed through an optional interface, not the
// portable driver.
//
// A read or an update of an absent resource returns NotFound. A delete reports
// whether the resource existed.
type EventGridSystemTopics interface {
	// CreateOrUpdateSystemTopic creates or replaces a system topic.
	CreateOrUpdateSystemTopic(ctx context.Context, ref EventGridRef, in EventGridSystemTopicInput) (*EventGridSystemTopic, error)
	// SetSystemTopicTags replaces the tags of a system topic.
	SetSystemTopicTags(ctx context.Context, ref EventGridRef, tags map[string]string) (*EventGridSystemTopic, error)
	// GetSystemTopic returns one system topic.
	GetSystemTopic(ctx context.Context, ref EventGridRef) (*EventGridSystemTopic, error)
	// DeleteSystemTopic deletes a system topic with its event subscriptions.
	DeleteSystemTopic(ctx context.Context, ref EventGridRef) (existed bool, err error)
	// ListSystemTopics returns a resource group's system topics, or a
	// subscription's when resourceGroup is empty, ordered by name.
	ListSystemTopics(ctx context.Context, subscription, resourceGroup string) ([]EventGridSystemTopic, error)

	// PutSystemTopicSubscription creates or replaces an event subscription. From
	// then on the events of the topic's source that match its filter are
	// delivered to its destination.
	PutSystemTopicSubscription(ctx context.Context, topic EventGridRef, sub EventGridSubscription) error
	// GetSystemTopicSubscription returns one event subscription.
	GetSystemTopicSubscription(ctx context.Context, topic EventGridRef, name string) (*EventGridSubscription, error)
	// DeleteSystemTopicSubscription deletes an event subscription.
	DeleteSystemTopicSubscription(ctx context.Context, topic EventGridRef, name string) (existed bool, err error)
	// ListSystemTopicSubscriptions returns a system topic's event subscriptions,
	// ordered by name.
	ListSystemTopicSubscriptions(ctx context.Context, topic EventGridRef) ([]EventGridSubscription, error)
}

// EventGridSystemTopicInput is the settable part of a system topic. A replace
// with an empty Source keeps the source and topic type.
type EventGridSystemTopicInput struct {
	Location  string
	Tags      map[string]string
	Source    string
	TopicType string
}

// EventGridSystemTopic is an Azure Event Grid system topic.
type EventGridSystemTopic struct {
	Subscription  string `json:"subscription"`
	ResourceGroup string `json:"resourceGroup"`
	Name          string `json:"name"`
	Location      string `json:"location"`
	// Source is the ARM id of the resource, resource group or subscription whose
	// events the topic carries.
	Source    string            `json:"source"`
	TopicType string            `json:"topicType"`
	Tags      map[string]string `json:"tags,omitempty"`
}

// EventGridSubscription is an event subscription. Properties is the caller's
// ARM properties object, kept as sent.
type EventGridSubscription struct {
	Name       string          `json:"name"`
	Properties json.RawMessage `json:"properties,omitempty"`
}
