package driver

import "context"

// EventEntryPublisher is an OPTIONAL capability, discovered by type assertion:
// AWS EventBridge reports the outcome of each entry, in the order sent.
type EventEntryPublisher interface {
	PutEventEntries(ctx context.Context, events []Event) ([]PutEventsEntryResult, error)
}

// EndpointEventPublisher is an OPTIONAL capability, discovered by type
// assertion: AWS EventBridge takes events through a global endpoint.
type EndpointEventPublisher interface {
	PutEndpointEventEntries(ctx context.Context, endpointID string, events []Event) ([]PutEventsEntryResult, error)
}
