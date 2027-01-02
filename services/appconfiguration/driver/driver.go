// Package driver holds the types of Azure App Configuration
// (Microsoft.AppConfiguration/configurationStores) implementations: stores,
// their access keys and the input that writes a store. It is an Azure-only
// service, so it has a single provider implementation.
package driver

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
)

const (
	// ProviderNamespace is the ARM provider namespace.
	ProviderNamespace = "Microsoft.AppConfiguration"
	// ResourceType is the ARM resource type segment.
	ResourceType = "configurationStores"
)

// Sku is the pricing tier of a configuration store. Real Azure models the sku as
// a single-field object {name}; azurerm's plain-string sku maps onto Name.
type Sku struct {
	Name string `json:"name"`
}

// UserAssignedValue is the pair of ids Azure mints for a user-assigned identity
// once it is attached to a resource.
type UserAssignedValue struct {
	PrincipalID string `json:"principalId"`
	ClientID    string `json:"clientId"`
}

// Identity is a managed identity attached to a configuration store. Type is one
// of SystemAssigned, UserAssigned, "SystemAssigned, UserAssigned" or None.
// PrincipalID and TenantID are populated only for a system-assigned identity.
type Identity struct {
	Type         string                       `json:"type"`
	PrincipalID  string                       `json:"principalId,omitempty"`
	TenantID     string                       `json:"tenantId,omitempty"`
	UserAssigned map[string]UserAssignedValue `json:"userAssignedIdentities,omitempty"`
}

// KeyVaultProperties is the customer-managed-key configuration for encryption.
type KeyVaultProperties struct {
	KeyIdentifier    string `json:"keyIdentifier,omitempty"`
	IdentityClientID string `json:"identityClientId,omitempty"`
}

// Encryption is the encryption-at-rest configuration of a store, stored verbatim
// so it round-trips.
type Encryption struct {
	KeyVaultProperties *KeyVaultProperties `json:"keyVaultProperties,omitempty"`
}

// DataPlaneProxy is the ARM data-plane-proxy configuration, stored verbatim.
type DataPlaneProxy struct {
	AuthenticationMode    string `json:"authenticationMode,omitempty"`
	PrivateLinkDelegation string `json:"privateLinkDelegation,omitempty"`
}

// AccessKey is one of the four minted access keys. Value is the shared secret;
// the connection string is derived from the store endpoint and this key.
type AccessKey struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Value    string `json:"value"`
	ReadOnly bool   `json:"readOnly"`
}

// ConfigurationStore is a stored Microsoft.AppConfiguration/configurationStores
// resource. Subscription, ResourceGroup and Name preserve the caller's casing;
// the computed fields are minted at create and never regenerated on a read.
type ConfigurationStore struct {
	Subscription  string            `json:"subscription"`
	ResourceGroup string            `json:"resourceGroup"`
	Name          string            `json:"name"`
	Location      string            `json:"location"`
	Tags          map[string]string `json:"tags,omitempty"`
	Sku           *Sku              `json:"sku,omitempty"`
	Identity      *Identity         `json:"identity,omitempty"`

	DisableLocalAuth          *bool           `json:"disableLocalAuth,omitempty"`
	EnablePurgeProtection     *bool           `json:"enablePurgeProtection,omitempty"`
	PublicNetworkAccess       string          `json:"publicNetworkAccess,omitempty"`
	SoftDeleteRetentionInDays *int            `json:"softDeleteRetentionInDays,omitempty"`
	Encryption                *Encryption     `json:"encryption,omitempty"`
	DataPlaneProxy            *DataPlaneProxy `json:"dataPlaneProxy,omitempty"`

	Endpoint          string      `json:"endpoint"`
	ProvisioningState string      `json:"provisioningState"`
	CreationDate      string      `json:"creationDate"`
	Keys              []AccessKey `json:"keys"`

	// DeletionDate and ScheduledPurgeDate are set on a soft-deleted store only.
	DeletionDate       string `json:"deletionDate,omitempty"`
	ScheduledPurgeDate string `json:"scheduledPurgeDate,omitempty"`
}

// NameAvailability answers whether a new store can take a name. Reason and
// Message are empty when it can.
type NameAvailability struct {
	Available bool
	Reason    string
	Message   string
}

// ARMID returns the fully-qualified ARM resource id.
func (s *ConfigurationStore) ARMID() string {
	return idgen.AzureID(s.Subscription, s.ResourceGroup, ProviderNamespace, ResourceType, s.Name)
}

// ConnectionString builds the connection string for one of the store's keys.
func (s *ConfigurationStore) ConnectionString(k *AccessKey) string {
	return "Endpoint=" + s.Endpoint + ";Id=" + k.ID + ";Secret=" + k.Value
}

// Input carries the mutable fields of a create/update request.
type Input struct {
	Location                  string
	Tags                      map[string]string
	Sku                       *Sku
	Identity                  *Identity
	DisableLocalAuth          *bool
	EnablePurgeProtection     *bool
	PublicNetworkAccess       string
	SoftDeleteRetentionInDays *int
	Encryption                *Encryption
	DataPlaneProxy            *DataPlaneProxy
	// CreateMode "Recover" brings back the deleted store of the name.
	CreateMode string
}

// ConfigurationStores is the control plane of the configuration stores.
//
//cloudemu:primary
type ConfigurationStores interface {
	// CreateOrUpdate writes a store and reports whether it is new.
	CreateOrUpdate(ctx context.Context, sub, rg, name string, in *Input) (ConfigurationStore, bool, error)
	Get(ctx context.Context, sub, rg, name string) (ConfigurationStore, error)
	// Delete removes a store and reports whether it existed.
	Delete(ctx context.Context, sub, rg, name string) (bool, error)
	ListByResourceGroup(ctx context.Context, sub, rg string) ([]ConfigurationStore, error)
	ListBySubscription(ctx context.Context, sub string) ([]ConfigurationStore, error)
	// RegenerateKey returns the store and its key with the given id, or
	// NotFound.
	RegenerateKey(ctx context.Context, sub, rg, name, id string) (ConfigurationStore, AccessKey, error)
	// CheckName reports whether a new store can take the name.
	CheckName(ctx context.Context, name string) (NameAvailability, error)
	// ListDeleted returns the soft-deleted stores of a subscription.
	ListDeleted(ctx context.Context, sub string) ([]ConfigurationStore, error)
	// GetDeleted returns a soft-deleted store, or NotFound.
	GetDeleted(ctx context.Context, sub, location, name string) (ConfigurationStore, error)
	// PurgeDeleted removes a soft-deleted store for good.
	PurgeDeleted(ctx context.Context, sub, location, name string) error
}
