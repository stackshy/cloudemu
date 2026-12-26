// Package driver defines the contract for Azure Digital Twins
// (Microsoft.DigitalTwins/digitalTwinsInstances): the ARM control plane of the
// instances.
//
// Digital Twins is Azure-only, so AWS and GCP have no counterpart. A get of a
// missing instance returns NotFound. A delete reports whether it existed,
// because ARM answers the delete of an absent resource with success.
package driver

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
)

const (
	// ProviderNamespace is the ARM provider namespace.
	ProviderNamespace = "Microsoft.DigitalTwins"
	// ResourceType is the ARM resource type segment.
	ResourceType = "digitalTwinsInstances"
)

// DigitalTwins manages the Digital Twins instances.
//
//cloudemu:primary
type DigitalTwins interface {
	// CreateOrUpdate creates a new Digital Twins instance or updates an existing one.
	// Computed fields (hostName, provisioningState, identity ids, createdTime) are
	// minted once at create and preserved across updates, so they stay stable.
	// Location is immutable in real Azure and is preserved on update. It returns
	// the stored resource and whether it was newly created.
	CreateOrUpdate(ctx context.Context, sub, rg, name string, in Input) (Instance, bool, error)
	// Get returns the resource, or a NotFound error.
	Get(ctx context.Context, sub, rg, name string) (Instance, error)
	// Delete removes the resource, reporting whether it existed.
	Delete(ctx context.Context, sub, rg, name string) (bool, error)
	// ListByResourceGroup returns every resource in the given resource group, sorted by name.
	ListByResourceGroup(ctx context.Context, sub, rg string) ([]Instance, error)
	// ListBySubscription returns every resource in the subscription, sorted by name.
	ListBySubscription(ctx context.Context, sub string) ([]Instance, error)
	// PurgeResourceGroup deletes every Digital Twins instance under sub/rg, so a resource-group delete cascades into its instances.
	PurgeResourceGroup(ctx context.Context, sub, rg string) error
}

// UserAssignedValue is the pair of ids Azure mints for a user-assigned identity
// once it is attached to a resource.
type UserAssignedValue struct {
	PrincipalID string `json:"principalId"`
	ClientID    string `json:"clientId"`
}

// Identity is a managed identity attached to a Digital Twins instance. Type is
// one of SystemAssigned, UserAssigned or "SystemAssigned,UserAssigned".
// PrincipalID and TenantID are populated only for a system-assigned identity.
type Identity struct {
	Type         string                       `json:"type"`
	PrincipalID  string                       `json:"principalId,omitempty"`
	TenantID     string                       `json:"tenantId,omitempty"`
	UserAssigned map[string]UserAssignedValue `json:"userAssignedIdentities,omitempty"`
}

// Instance is a stored Microsoft.DigitalTwins/digitalTwinsInstances resource.
// Subscription, ResourceGroup and Name preserve the caller's casing; the
// computed fields are minted at create and never regenerated on a read.
type Instance struct {
	Subscription        string            `json:"subscription"`
	ResourceGroup       string            `json:"resourceGroup"`
	Name                string            `json:"name"`
	Location            string            `json:"location"`
	Tags                map[string]string `json:"tags,omitempty"`
	Identity            *Identity         `json:"identity,omitempty"`
	PublicNetworkAccess string            `json:"publicNetworkAccess,omitempty"`

	HostName          string `json:"hostName"`
	ProvisioningState string `json:"provisioningState"`
	CreatedTime       string `json:"createdTime,omitempty"`
	LastUpdatedTime   string `json:"lastUpdatedTime,omitempty"`
}

// ARMID returns the fully-qualified ARM resource id, with the canonical
// provider/type casing real Azure emits.
func (i *Instance) ARMID() string {
	return idgen.AzureID(i.Subscription, i.ResourceGroup, ProviderNamespace, ResourceType, i.Name)
}

// Input carries the mutable fields of a create/update request.
type Input struct {
	Location            string
	Tags                map[string]string
	Identity            *Identity
	PublicNetworkAccess string
}
