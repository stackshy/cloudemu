package driver

import (
	"context"
	"maps"

	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	// accessEnabled is the network access of a workspace that sets none.
	accessEnabled = "Enabled"
	// noDailyQuota is the daily cap of a workspace that has none.
	noDailyQuota = -1
)

// AzureLogging is an optional capability: Log Analytics workspaces with the ARM
// attributes a log group has no field for, and their child resources. A
// workspace is a log group, named only within its resource group. A missing
// workspace is NotFound. providers/azure/loganalytics implements it.
type AzureLogging interface {
	// CreateOrUpdateWorkspace creates a workspace or updates the one in the scope.
	// It reports whether the workspace is new. The settings are replaced; an
	// empty location, SKU, retention or tag map keeps the stored value.
	CreateOrUpdateWorkspace(ctx context.Context, cfg *WorkspaceConfig) (*Workspace, bool, error)
	// UpdateWorkspace changes the set fields of an existing workspace, like an ARM PATCH.
	// A field that is left empty keeps its value, a tag map replaces the tags.
	UpdateWorkspace(ctx context.Context, cfg *WorkspaceConfig) (*Workspace, error)
	// GetWorkspace returns one workspace.
	GetWorkspace(ctx context.Context, subscription, resourceGroup, name string) (*Workspace, error)
	// ListWorkspaces returns the workspaces in a scope.
	ListWorkspaces(ctx context.Context, filter scope.Scope) ([]Workspace, error)
	// DeleteWorkspace deletes a workspace with its child resources.
	DeleteWorkspace(ctx context.Context, subscription, resourceGroup, name string) error

	// PutWorkspaceChild creates or replaces a child of a workspace.
	PutWorkspaceChild(ctx context.Context, subscription, resourceGroup, workspace string, child *ChildResource) (*ChildResource, error)
	// GetWorkspaceChild returns one child, or NotFound.
	GetWorkspaceChild(ctx context.Context, subscription, resourceGroup, workspace, kind, name string) (*ChildResource, error)
	// DeleteWorkspaceChild deletes one child and reports whether it existed.
	DeleteWorkspaceChild(ctx context.Context, subscription, resourceGroup, workspace, kind, name string) (bool, error)
	// ListWorkspaceChildren returns the children of one kind, ordered by name.
	ListWorkspaceChildren(ctx context.Context, subscription, resourceGroup, workspace, kind string) ([]ChildResource, error)
}

// WorkspaceConfig is the input to CreateOrUpdateWorkspace.
type WorkspaceConfig struct {
	LogGroupConfig

	Location string
	SKU      string
	Settings WorkspaceSettings
}

// Workspace is a log group with its ARM attributes.
type Workspace struct {
	LogGroupInfo

	Meta WorkspaceMeta
}

// WorkspaceMeta holds the Azure-only ARM attributes of a workspace that the
// portable log group has no field for: the location supplied on create, the
// workspace GUID (customerId) Azure assigns, the pricing SKU and the writable
// settings azurerm reads back.
type WorkspaceMeta struct {
	Location   string            `json:"location,omitempty"`
	CustomerID string            `json:"customerId"`
	SKU        string            `json:"sku"`
	Settings   WorkspaceSettings `json:"settings"`
}

// WorkspaceSettings are the writable workspace properties: features, public
// network access, the CMK-for-query flag and the daily cap. Empty fields read
// back as the real defaults.
type WorkspaceSettings struct {
	Features        map[string]any `json:"features,omitempty"`
	IngestionAccess string         `json:"ingestionAccess,omitempty"`
	QueryAccess     string         `json:"queryAccess,omitempty"`
	ForceCmk        *bool          `json:"forceCmk,omitempty"`
	DailyQuotaGb    *float64       `json:"dailyQuotaGb,omitempty"`
}

// EffectiveFeatures returns properties.features: what the caller sent over the
// real defaults. azurerm polls a new workspace until
// enableLogAccessUsingOnlyResourcePermissions is present.
func (s *WorkspaceSettings) EffectiveFeatures() map[string]any {
	out := map[string]any{
		"enableLogAccessUsingOnlyResourcePermissions": true,
		"legacy":        0,
		"searchVersion": 1,
	}

	maps.Copy(out, s.Features)

	return out
}

// DailyQuota returns the daily cap in GB, -1 when uncapped.
func (s *WorkspaceSettings) DailyQuota() float64 {
	if s.DailyQuotaGb != nil {
		return *s.DailyQuotaGb
	}

	return noDailyQuota
}

// Access returns v, or Enabled when unset.
func Access(v string) string {
	if v == "" {
		return accessEnabled
	}

	return v
}

// ChildResource is a workspace child (savedSearch, table, dataExport). The
// provider sets Workspace, the key of the parent.
type ChildResource struct {
	Workspace  string         `json:"workspace"`
	Kind       string         `json:"kind"`
	Name       string         `json:"name"`
	Etag       string         `json:"etag,omitempty"`
	Properties map[string]any `json:"properties,omitempty"`
}
