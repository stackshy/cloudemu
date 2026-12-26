package driver

import "context"

// EventGridResourceEvents publishes the events Azure Resource Manager raises.
// It is consumed through an optional interface.
type EventGridResourceEvents interface {
	// PublishResourceEvents raises the event of a completed Resource Manager
	// operation at the scope of its subscription and of its resource group. It
	// does not wait for the delivery.
	PublishResourceEvents(ctx context.Context, op *ResourceOperation) error
}

// ResourceOperation is a Resource Manager operation that succeeded.
type ResourceOperation struct {
	Subscription string
	// ResourceGroup is empty for an operation outside a resource group.
	ResourceGroup string
	ResourceURI   string
	Provider      string
	// Name is the operation name, such as
	// Microsoft.Storage/storageAccounts/write. Its last segment is write, delete
	// or action.
	Name          string
	CorrelationID string
	HTTP          ResourceOperationRequest
}

// ResourceOperationRequest is the HTTP request behind a ResourceOperation.
type ResourceOperationRequest struct {
	ClientRequestID string
	ClientIPAddress string
	Method          string
	URL             string
}
