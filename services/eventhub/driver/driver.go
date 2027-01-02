// Package driver defines the contract for Azure Event Hubs
// (Microsoft.EventHub/namespaces): namespaces, their event hubs and network
// rule set, consumer groups, and authorization rules with their SAS keys.
//
// Event Hubs is Azure-only, so AWS and GCP have no counterpart. The contract
// is the ARM control plane; events travel over AMQP and Kafka, which cloudemu
// does not serve.
//
// A get, a create or a list under a missing parent returns NotFound. A delete
// reports whether the resource existed, because ARM answers the delete of an
// absent resource with success.
package driver

import (
	"context"
	"time"
)

// EventHub is the Event Hubs control plane.
//
//cloudemu:primary
type EventHub interface {
	Namespaces
	Hubs
	ConsumerGroups
	AuthorizationRules
}

// Hubs manages the event hubs of a namespace.
type Hubs interface {
	// CreateOrUpdateEventHub creates or replaces an event hub.
	// A new hub gets the $Default consumer group.
	CreateOrUpdateEventHub(ctx context.Context, ns NamespaceRef, name string, in HubInput) (*Hub, error)
	// GetEventHub returns one event hub.
	GetEventHub(ctx context.Context, ns NamespaceRef, name string) (*Hub, error)
	// DeleteEventHub deletes an event hub with its consumer groups and rules.
	DeleteEventHub(ctx context.Context, ns NamespaceRef, name string) (existed bool, err error)
	// ListEventHubs returns the event hubs of a namespace, ordered by name.
	ListEventHubs(ctx context.Context, ns NamespaceRef) ([]Hub, error)
}

// HubRef names an event hub in its namespace.
type HubRef struct {
	Namespace NamespaceRef
	Name      string
}

// HubInput is the settable part of an event hub. A nil field takes its
// default: 4 partitions, 7 days of retention. An omitted status keeps the
// current status, or defaults to Active on creation.
type HubInput struct {
	PartitionCount         *int64
	MessageRetentionInDays *int64
	Status                 *string
}

// Hub is an event hub.
type Hub struct {
	Name                   string    `json:"name"`
	PartitionCount         int64     `json:"partitionCount"`
	MessageRetentionInDays int64     `json:"messageRetentionInDays"`
	Status                 string    `json:"status"`
	PartitionIDs           []string  `json:"partitionIds"`
	CreatedAt              time.Time `json:"createdAt"`
	UpdatedAt              time.Time `json:"updatedAt"`
}
