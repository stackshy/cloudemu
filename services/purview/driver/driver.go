// Package driver defines the contract for Microsoft Purview
// (Microsoft.Purview/accounts): the ARM control plane of the accounts. The
// catalog and scan data planes are not part of it.
//
// Purview is Azure-only, so AWS and GCP have no counterpart. A get of a missing
// account returns NotFound. A delete reports whether it existed, because ARM
// answers the delete of an absent resource with success.
package driver

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
)

const (
	// ProviderNamespace is the ARM provider namespace.
	ProviderNamespace = "Microsoft.Purview"
	// ResourceType is the ARM resource type segment.
	ResourceType = "accounts"
)

// Operation describes one RBAC operation exposed at
// GET /providers/Microsoft.Purview/operations.
type Operation struct {
	Name         string
	Origin       string
	IsDataAction bool
	Provider     string
	Resource     string
	Operation    string
	Description  string
}

// Purview manages the Purview accounts.
//
//cloudemu:primary
type Purview interface {
	// CreateOrUpdate creates a new Purview account or updates an existing one.
	// Computed fields (endpoints, managedResources, identity ids) are minted
	// deterministically so they stay stable across updates. Location and the
	// managed resource group name are immutable and preserved on update. It
	// returns the stored resource and whether it was newly created.
	CreateOrUpdate(
		ctx context.Context, sub, rg, name, location string, in *Input,
	) (Account, bool, error)
	// Get returns the resource, or a NotFound error.
	Get(ctx context.Context, sub, rg, name string) (Account, error)
	// ListKeys returns the deterministic Atlas Kafka connection strings for the account, or a NotFound error.
	// Real Azure mints per-account keys; here they are derived from the name so
	// they are stable across reads.
	ListKeys(ctx context.Context, sub, rg, name string) (Keys, error)
	// Delete removes the resource, reporting whether it existed.
	Delete(ctx context.Context, sub, rg, name string) (bool, error)
	// ListByResourceGroup returns every resource in the group, sorted by name.
	ListByResourceGroup(ctx context.Context, sub, rg string) ([]Account, error)
	// ListBySubscription returns every resource in the subscription, sorted by name.
	ListBySubscription(ctx context.Context, sub string) ([]Account, error)
	// ListOperations returns the Microsoft.Purview provider operations catalog.
	ListOperations(ctx context.Context) ([]Operation, error)
}

// UserAssignedValue is the pair of ids Azure mints for a user-assigned identity
// once it is attached to a resource.
type UserAssignedValue struct {
	PrincipalID string `json:"principalId"`
	ClientID    string `json:"clientId"`
}

// Identity is a managed identity attached to a Purview account. Type is one of
// SystemAssigned, UserAssigned or "SystemAssigned,UserAssigned". PrincipalID and
// TenantID are populated only for a system-assigned identity.
type Identity struct {
	Type         string                       `json:"type"`
	PrincipalID  string                       `json:"principalId,omitempty"`
	TenantID     string                       `json:"tenantId,omitempty"`
	UserAssigned map[string]UserAssignedValue `json:"userAssignedIdentities,omitempty"`
}

// Sku is the pricing tier of a Purview account. Name is the tier (e.g.
// "Standard"); Capacity is the provisioned capacity unit (1/4/16).
type Sku struct {
	Name     string `json:"name"`
	Capacity int    `json:"capacity"`
}

// Endpoints are the deterministic, service-minted data-plane endpoints of a
// Purview account.
type Endpoints struct {
	Catalog  string `json:"catalog"`
	Guardian string `json:"guardian"`
	Scan     string `json:"scan"`
}

// ManagedResources are the deterministic ARM ids of the resources Azure
// provisions in the account's managed resource group.
type ManagedResources struct {
	ResourceGroup     string `json:"resourceGroup"`
	StorageAccount    string `json:"storageAccount"`
	EventHubNamespace string `json:"eventHubNamespace"`
}

// Account is a stored Microsoft.Purview/accounts resource. Subscription,
// ResourceGroup and Name preserve the caller's casing; the computed fields are
// minted at create and never regenerated on a read.
type Account struct {
	Subscription  string            `json:"subscription"`
	ResourceGroup string            `json:"resourceGroup"`
	Name          string            `json:"name"`
	Location      string            `json:"location"`
	Tags          map[string]string `json:"tags,omitempty"`
	Identity      *Identity         `json:"identity,omitempty"`
	Sku           *Sku              `json:"sku,omitempty"`

	// Writable properties (ARM enum strings / config).
	PublicNetworkAccess      string `json:"publicNetworkAccess"`
	ManagedEventHubState     string `json:"managedEventHubState"`
	ManagedResourceGroupName string `json:"managedResourceGroupName"`

	// Computed, stable fields.
	ProvisioningState string            `json:"provisioningState"`
	FriendlyName      string            `json:"friendlyName"`
	Endpoints         *Endpoints        `json:"endpoints"`
	ManagedResources  *ManagedResources `json:"managedResources"`
}

// ARMID returns the fully-qualified ARM resource id.
func (s *Account) ARMID() string {
	return idgen.AzureID(s.Subscription, s.ResourceGroup, ProviderNamespace, ResourceType, s.Name)
}

// Keys are the deterministic Atlas Kafka connection strings ListKeys returns.
type Keys struct {
	AtlasKafkaPrimaryEndpoint   string
	AtlasKafkaSecondaryEndpoint string
}

// Input carries the mutable fields of a create/update request. The pointer
// fields distinguish "not supplied" (nil, preserve existing) from an explicit
// value, so a PATCH overlays only what it names.
type Input struct {
	Tags                     map[string]string
	Identity                 *Identity
	Sku                      *Sku
	PublicNetworkAccess      *string
	ManagedEventHubState     *string
	ManagedResourceGroupName *string
}
