// Package driver defines the contract for Azure Dev Center
// (Microsoft.DevCenter/devcenters): the ARM control plane of the dev centers.
//
// Dev Center is Azure-only, so AWS and GCP have no counterpart. A get of a
// missing dev center returns NotFound. A delete reports whether it existed,
// because ARM answers the delete of an absent resource with success.
package driver

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
)

const (
	// ProviderNamespace is the ARM provider namespace.
	ProviderNamespace = "Microsoft.DevCenter"
	// ResourceType is the ARM resource type segment.
	ResourceType = "devcenters"
)

// DevCenters manages the dev centers.
//
//cloudemu:primary
type DevCenters interface {
	// CreateOrUpdate creates a new dev center or updates an existing one.
	// Computed fields (devCenterUri, identity ids) are minted deterministically so
	// they stay stable across updates. Location is immutable and preserved on
	// update. It returns the stored resource and whether it was newly created.
	CreateOrUpdate(
		ctx context.Context, sub, rg, name, location string, in *Input,
	) (DevCenter, bool, error)
	// Get returns the resource, or a NotFound error.
	Get(ctx context.Context, sub, rg, name string) (DevCenter, error)
	// Delete removes the resource, reporting whether it existed.
	Delete(ctx context.Context, sub, rg, name string) (bool, error)
	// ListByResourceGroup returns every resource in the group, sorted by name.
	ListByResourceGroup(ctx context.Context, sub, rg string) ([]DevCenter, error)
	// ListBySubscription returns every resource in the subscription, sorted by name.
	ListBySubscription(ctx context.Context, sub string) ([]DevCenter, error)
	// PurgeResourceGroup deletes every dev center under sub/rg, so a resource-group delete cascades into its dev centers.
	PurgeResourceGroup(ctx context.Context, sub, rg string) error
}

// UserAssignedValue is the pair of ids Azure mints for a user-assigned identity
// once it is attached to a resource.
type UserAssignedValue struct {
	PrincipalID string `json:"principalId"`
	ClientID    string `json:"clientId"`
}

// Identity is a managed identity attached to a dev center. Type is one of
// SystemAssigned, UserAssigned or "SystemAssigned,UserAssigned". PrincipalID and
// TenantID are populated only for a system-assigned identity.
type Identity struct {
	Type         string                       `json:"type"`
	PrincipalID  string                       `json:"principalId,omitempty"`
	TenantID     string                       `json:"tenantId,omitempty"`
	UserAssigned map[string]UserAssignedValue `json:"userAssignedIdentities,omitempty"`
}

// DevCenter is a stored Microsoft.DevCenter/devcenters resource. Subscription,
// ResourceGroup and Name preserve the caller's casing; the computed fields are
// minted at create and never regenerated on a read.
type DevCenter struct {
	Subscription  string            `json:"subscription"`
	ResourceGroup string            `json:"resourceGroup"`
	Name          string            `json:"name"`
	Location      string            `json:"location"`
	Tags          map[string]string `json:"tags,omitempty"`
	Identity      *Identity         `json:"identity,omitempty"`

	// Writable properties.
	DisplayName                 string `json:"displayName,omitempty"`
	CatalogItemSyncEnableStatus string `json:"catalogItemSyncEnableStatus"`

	// Computed, stable fields.
	ProvisioningState string `json:"provisioningState"`
	DevCenterURI      string `json:"devCenterUri"`
}

// ARMID returns the fully-qualified ARM resource id.
func (s *DevCenter) ARMID() string {
	return idgen.AzureID(s.Subscription, s.ResourceGroup, ProviderNamespace, ResourceType, s.Name)
}

// Input carries the mutable fields of a create/update request. The pointer
// fields distinguish "not supplied" (nil, preserve existing) from an explicit
// value, so a PATCH overlays only what it names.
type Input struct {
	Tags                        map[string]string
	Identity                    *Identity
	DisplayName                 *string
	CatalogItemSyncEnableStatus *string
}
