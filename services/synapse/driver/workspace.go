package driver

import (
	"context"
	"encoding/json"
)

// Workspaces manages the workspaces.
type Workspaces interface {
	// CreateOrUpdateWorkspace creates or replaces a workspace and keeps its children.
	// created is false on a replace.
	CreateOrUpdateWorkspace(ctx context.Context, ref WorkspaceRef, in *WorkspaceInput) (ws *Workspace, created bool, err error)
	// UpdateWorkspace changes only the fields the input sets.
	// The SQL administrator login cannot change after the create.
	UpdateWorkspace(ctx context.Context, ref WorkspaceRef, in *WorkspaceInput) (*Workspace, error)
	// GetWorkspace returns one workspace.
	GetWorkspace(ctx context.Context, ref WorkspaceRef) (*Workspace, error)
	// DeleteWorkspace deletes a workspace with its pools and integration runtimes.
	DeleteWorkspace(ctx context.Context, ref WorkspaceRef) (existed bool, err error)
	// ListWorkspaces returns a resource group's workspaces, or a subscription's when resourceGroup is empty.
	ListWorkspaces(ctx context.Context, subscription, resourceGroup string) ([]Workspace, error)
	// PurgeResourceGroup deletes every workspace of a resource group.
	PurgeResourceGroup(ctx context.Context, subscription, resourceGroup string) error
}

// WorkspaceRef names a workspace in its resource group.
type WorkspaceRef struct {
	Subscription  string
	ResourceGroup string
	Name          string
}

// WorkspaceInput is the settable part of a workspace. The SQL administrator
// password is not part of it: no read returns it and nothing checks it.
type WorkspaceInput struct {
	Location                 string
	Tags                     map[string]string
	Identity                 json.RawMessage
	DefaultDataLakeStorage   *DataLakeStorage
	SQLAdministratorLogin    string
	ManagedResourceGroupName string
	ManagedVirtualNetwork    string
	PublicNetworkAccess      string
}

// DataLakeStorage is the storage account a workspace works on.
type DataLakeStorage struct {
	AccountURL                   string `json:"accountUrl,omitempty"`
	Filesystem                   string `json:"filesystem,omitempty"`
	ResourceID                   string `json:"resourceId,omitempty"`
	CreateManagedPrivateEndpoint *bool  `json:"createManagedPrivateEndpoint,omitempty"`
}

// Workspace is a Synapse workspace.
type Workspace struct {
	ID            string            `json:"id"`
	Subscription  string            `json:"subscription"`
	ResourceGroup string            `json:"resourceGroup"`
	Name          string            `json:"name"`
	Location      string            `json:"location"`
	Tags          map[string]string `json:"tags,omitempty"`
	// Identity is the managed identity block as the caller sent it.
	Identity                 json.RawMessage   `json:"identity,omitempty"`
	DefaultDataLakeStorage   *DataLakeStorage  `json:"defaultDataLakeStorage,omitempty"`
	SQLAdministratorLogin    string            `json:"sqlAdministratorLogin,omitempty"`
	ManagedResourceGroupName string            `json:"managedResourceGroupName,omitempty"`
	ManagedVirtualNetwork    string            `json:"managedVirtualNetwork,omitempty"`
	PublicNetworkAccess      string            `json:"publicNetworkAccess,omitempty"`
	ProvisioningState        string            `json:"provisioningState"`
	ConnectivityEndpoints    map[string]string `json:"connectivityEndpoints"`
	WorkspaceUID             string            `json:"workspaceUid"`
}
