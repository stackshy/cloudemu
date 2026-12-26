package driver

import "context"

// EventGrid is what Azure Event Grid adds to the portable driver: the resources
// that have no event bus behind them, the topic keys and the Resource Manager
// events.
type EventGrid interface {
	EventGridDomains
	EventGridSystemTopics
	EventGridScopedSubscriptions
	EventGridTopicKeys
	EventGridResourceEvents
	// PurgeResourceGroup deletes everything a resource group holds.
	PurgeResourceGroup(ctx context.Context, subscription, resourceGroup string) error
}
