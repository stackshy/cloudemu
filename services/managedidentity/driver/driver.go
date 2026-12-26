// Package driver defines the contract for Azure user-assigned managed identities
// (Microsoft.ManagedIdentity/userAssignedIdentities) and their federated
// credentials.
//
// Managed identities are Azure-only; AWS roles and GCP service accounts are in
// services/iam. A get, a create or a list under a missing identity returns
// NotFound. A delete reports whether the resource existed, because ARM answers
// the delete of an absent resource with success.
package driver

import (
	"context"
)

const (
	// ProviderNamespace is the ARM provider namespace, used when composing a
	// resource's fully-qualified id.
	ProviderNamespace = "Microsoft.ManagedIdentity"
	// ResourceType is the ARM resource type segment.
	ResourceType = "userAssignedIdentities"
)

// ManagedIdentities manages the identities and their federated credentials.
//
//cloudemu:primary
type ManagedIdentities interface {
	// CreateOrUpdate creates a new identity or updates an existing one.
	// The three ids are minted only on first create and preserved across updates;
	// only Location and Tags are mutable. It returns the stored identity and
	// whether it was newly created.
	CreateOrUpdate(ctx context.Context, sub, rg, name string, in Input) (Identity, bool, error)
	// Get returns the identity, or a NotFound error.
	Get(ctx context.Context, sub, rg, name string) (Identity, error)
	// Delete removes the identity, reporting whether it existed.
	Delete(ctx context.Context, sub, rg, name string) (bool, error)
	// ListByResourceGroup returns every identity in the given resource group, sorted by name.
	ListByResourceGroup(ctx context.Context, sub, rg string) ([]Identity, error)
	// ListBySubscription returns every identity in the subscription, sorted by name.
	ListBySubscription(ctx context.Context, sub string) ([]Identity, error)
	// PurgeResourceGroup deletes every identity under sub/rg, so a resource-group delete cascades into its identities.
	PurgeResourceGroup(ctx context.Context, sub, rg string) error
	// CreateOrUpdateFIC creates or replaces a credential under an existing identity, reporting whether it was created.
	// A missing identity is NotFound; a second credential with the same issuer and
	// subject is AlreadyExists.
	CreateOrUpdateFIC(ctx context.Context, sub, rg, identity, name string,
		in FICInput) (FederatedCredential, bool, error)
	// GetFIC returns a credential, or NotFound.
	GetFIC(ctx context.Context, sub, rg, identity, name string) (FederatedCredential, error)
	// DeleteFIC removes a credential, reporting whether it existed.
	DeleteFIC(ctx context.Context, sub, rg, identity, name string) bool
	// ListFICs returns an identity's credentials sorted by name; a missing identity is NotFound.
	ListFICs(ctx context.Context, sub, rg, identity string) ([]FederatedCredential, error)
}

// Identity is a stored user-assigned managed identity. Subscription, Resource
// Group and Name preserve the caller's original casing for the response; the
// three ids are minted once at create time and never change.
type Identity struct {
	Subscription  string            `json:"subscription"`
	ResourceGroup string            `json:"resourceGroup"`
	Name          string            `json:"name"`
	Location      string            `json:"location"`
	Tags          map[string]string `json:"tags,omitempty"`
	ClientID      string            `json:"clientId"`
	PrincipalID   string            `json:"principalId"`
	TenantID      string            `json:"tenantId"`
}

// ARMID returns the fully-qualified ARM resource id for the identity, with the
// canonical provider/type casing real Azure emits.
func (id *Identity) ARMID() string {
	return "/subscriptions/" + id.Subscription +
		"/resourceGroups/" + id.ResourceGroup +
		"/providers/" + ProviderNamespace +
		"/" + ResourceType +
		"/" + id.Name
}

// Input carries the mutable fields of a create/update request.
type Input struct {
	Location string
	Tags     map[string]string
}
