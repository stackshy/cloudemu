package driver

import (
	"context"
	"time"
)

// ConsumerGroups manages the consumer groups of an event hub.
type ConsumerGroups interface {
	// CreateOrUpdateConsumerGroup creates a consumer group or replaces its metadata.
	CreateOrUpdateConsumerGroup(ctx context.Context, hub HubRef, name, userMetadata string) (*ConsumerGroup, error)
	// GetConsumerGroup returns one consumer group.
	GetConsumerGroup(ctx context.Context, hub HubRef, name string) (*ConsumerGroup, error)
	// DeleteConsumerGroup deletes a consumer group; $Default returns InvalidArgument.
	DeleteConsumerGroup(ctx context.Context, hub HubRef, name string) (existed bool, err error)
	// ListConsumerGroups returns the consumer groups of an event hub, ordered by name.
	ListConsumerGroups(ctx context.Context, hub HubRef) ([]ConsumerGroup, error)
}

// ConsumerGroup is a consumer group of an event hub.
type ConsumerGroup struct {
	Name         string    `json:"name"`
	UserMetadata string    `json:"userMetadata,omitempty"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}
