package driver

import "context"

// EventGridTopicTypes reads the topic types of Azure Event Grid: the Azure
// sources a system topic can stand for, and the events each publishes.
type EventGridTopicTypes interface {
	// ListTopicTypes returns the topic types, ordered by name.
	ListTopicTypes(ctx context.Context) ([]EventGridTopicType, error)
	// GetTopicType returns one topic type. The case of its name does not matter.
	GetTopicType(ctx context.Context, name string) (*EventGridTopicType, error)
}

// EventGridTopicType is a tenant-level topic type.
type EventGridTopicType struct {
	Name        string
	Provider    string
	DisplayName string
	Description string
	// RegionType is RegionalResource or GlobalResource.
	RegionType string
	// Scope is the scope a source of this type has, for example Resource.
	Scope string
	// SourceFormat is the ARM id of a source with placeholders.
	SourceFormat string
	EventTypes   []string
}
