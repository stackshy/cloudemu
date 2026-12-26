// Package driver defines the contract for Azure Load Testing
// (Microsoft.LoadTestService/loadTests): the ARM control plane of the load test
// resources.
//
// Load Testing is Azure-only, so AWS and GCP have no counterpart. A get of a
// missing resource returns NotFound. A delete reports whether it existed,
// because ARM answers the delete of an absent resource with success.
package driver

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
)

const (
	// ProviderNamespace is the ARM provider namespace.
	ProviderNamespace = "Microsoft.LoadTestService"
	// ResourceType is the ARM resource type segment.
	ResourceType = "loadTests"
)

// LoadTests manages the load test resources.
//
//cloudemu:primary
type LoadTests interface {
	// CreateOrUpdate creates a new load-test resource or updates an existing one.
	// Computed fields (dataPlaneURI, provisioningState, identity ids) are derived
	// deterministically, so they stay stable across updates. Location is immutable
	// in real Azure and is preserved on update. It returns the stored resource and
	// whether it was newly created.
	CreateOrUpdate(ctx context.Context, sub, rg, name string, in Input) (LoadTest, bool, error)
	// Get returns the resource, or a NotFound error.
	Get(ctx context.Context, sub, rg, name string) (LoadTest, error)
	// Delete removes the resource, reporting whether it existed.
	Delete(ctx context.Context, sub, rg, name string) (bool, error)
	// ListByResourceGroup returns every resource in the given resource group, sorted by name.
	ListByResourceGroup(ctx context.Context, sub, rg string) ([]LoadTest, error)
	// ListBySubscription returns every resource in the subscription, sorted by name.
	ListBySubscription(ctx context.Context, sub string) ([]LoadTest, error)
	// PurgeResourceGroup deletes every load-test resource under sub/rg, so a resource-group delete cascades into its load tests.
	PurgeResourceGroup(ctx context.Context, sub, rg string) error
}

// EncryptionIdentity selects the managed identity used for a customer-managed
// key. Type is SystemAssigned or UserAssigned; ResourceID is the user-assigned
// identity's ARM id (empty for SystemAssigned).
type EncryptionIdentity struct {
	Type       string `json:"type,omitempty"`
	ResourceID string `json:"resourceId,omitempty"`
}

// Encryption is a customer-managed-key (CMK) configuration.
type Encryption struct {
	KeyURL   string              `json:"keyUrl,omitempty"`
	Identity *EncryptionIdentity `json:"identity,omitempty"`
}

// UserAssignedValue is the pair of ids Azure mints for a user-assigned identity
// once it is attached to a resource.
type UserAssignedValue struct {
	PrincipalID string `json:"principalId"`
	ClientID    string `json:"clientId"`
}

// Identity is a managed identity attached to a load-test resource. Type is one
// of SystemAssigned, UserAssigned or "SystemAssigned,UserAssigned". PrincipalID
// and TenantID are populated only for a system-assigned identity.
type Identity struct {
	Type         string                       `json:"type"`
	PrincipalID  string                       `json:"principalId,omitempty"`
	TenantID     string                       `json:"tenantId,omitempty"`
	UserAssigned map[string]UserAssignedValue `json:"userAssignedIdentities,omitempty"`
}

// LoadTest is a stored Microsoft.LoadTestService/loadTests resource.
// Subscription, ResourceGroup and Name preserve the caller's casing; the
// computed fields are minted at create and never regenerated on a read.
type LoadTest struct {
	Subscription      string            `json:"subscription"`
	ResourceGroup     string            `json:"resourceGroup"`
	Name              string            `json:"name"`
	Location          string            `json:"location"`
	Tags              map[string]string `json:"tags,omitempty"`
	Description       string            `json:"description,omitempty"`
	Encryption        *Encryption       `json:"encryption,omitempty"`
	Identity          *Identity         `json:"identity,omitempty"`
	DataPlaneURI      string            `json:"dataPlaneUri"`
	ProvisioningState string            `json:"provisioningState"`
	CreatedAt         string            `json:"createdAt,omitempty"`
}

// ARMID returns the fully-qualified ARM resource id, with the canonical
// provider/type casing real Azure emits.
func (lt *LoadTest) ARMID() string {
	return idgen.AzureID(lt.Subscription, lt.ResourceGroup, ProviderNamespace, ResourceType, lt.Name)
}

// Input carries the mutable fields of a create/update request.
type Input struct {
	Location    string
	Tags        map[string]string
	Description string
	Identity    *Identity
	Encryption  *Encryption
}
