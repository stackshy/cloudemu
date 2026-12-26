package driver

import (
	"context"
	"encoding/json"
)

// IntegrationRuntimeStarted is the state of a started integration runtime.
const IntegrationRuntimeStarted = "Started"

// IntegrationRuntimes manages the integration runtimes of a workspace.
type IntegrationRuntimes interface {
	// CreateOrUpdateIntegrationRuntime creates or replaces an integration runtime.
	CreateOrUpdateIntegrationRuntime(
		ctx context.Context, ws WorkspaceRef, name string, properties json.RawMessage,
	) (*IntegrationRuntime, error)
	// GetIntegrationRuntime returns one integration runtime.
	GetIntegrationRuntime(ctx context.Context, ws WorkspaceRef, name string) (*IntegrationRuntime, error)
	// DeleteIntegrationRuntime deletes an integration runtime.
	DeleteIntegrationRuntime(ctx context.Context, ws WorkspaceRef, name string) (existed bool, err error)
	// ListIntegrationRuntimes returns the integration runtimes of a workspace, ordered by name.
	ListIntegrationRuntimes(ctx context.Context, ws WorkspaceRef) ([]IntegrationRuntime, error)
	// StartIntegrationRuntime starts an integration runtime and returns its status.
	StartIntegrationRuntime(ctx context.Context, ws WorkspaceRef, name string) (*IntegrationRuntimeStatus, error)
	// StopIntegrationRuntime stops an integration runtime.
	StopIntegrationRuntime(ctx context.Context, ws WorkspaceRef, name string) error
}

// IntegrationRuntime is an integration runtime. Properties is a union the
// "type" key selects (Managed or SelfHosted), kept as the caller sent it.
type IntegrationRuntime struct {
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Properties json.RawMessage `json:"properties,omitempty"`
}

// IntegrationRuntimeStatus is what a start returns.
type IntegrationRuntimeStatus struct {
	Name          string
	Type          string
	State         string
	WorkspaceName string
}
