// Package driver defines the contract for Azure Recovery Services
// (Microsoft.RecoveryServices/vaults): vaults, their backup and storage configs
// and their backup policies.
//
// The contract is the ARM control plane of Azure; AWS Backup and GCP Backup and
// DR have their own drivers. A get, a create or a list under a missing vault
// returns NotFound. A delete reports whether the resource existed, because ARM
// answers the delete of an absent resource with success.
package driver

import (
	"context"
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
)

const (
	// ProviderNamespace is the ARM provider namespace.
	ProviderNamespace = "Microsoft.RecoveryServices"
	// VaultType is the ARM vault resource-type segment.
	VaultType = "vaults"
)

// RecoveryServices manages the vaults, their configs and their backup policies.
//
//cloudemu:primary
type RecoveryServices interface {
	// CreateOrUpdateVault creates a new vault or replaces an existing one.
	// It has ARM PUT semantics: the properties block is replaced wholesale.
	// Computed fields (provisioningState, etag) and the system-assigned identity's
	// principal/tenant ids are minted once at create and preserved across updates.
	// Location is immutable in real Azure and is preserved on update. It returns
	// the stored vault and whether it was newly created.
	CreateOrUpdateVault(
		ctx context.Context, sub, rg, name, location string, in *VaultInput,
	) (Vault, bool, error)
	// UpdateVault applies an ARM PATCH.
	// Tags are replaced wholesale, sku and identity are re-resolved only when
	// supplied, and the properties block is merged key-by-key onto the stored one.
	// A PATCH on a missing vault is a NotFound.
	UpdateVault(ctx context.Context, sub, rg, name string, in *VaultInput) (Vault, error)
	// GetVault returns the vault, or a NotFound error.
	GetVault(ctx context.Context, sub, rg, name string) (Vault, error)
	// DeleteVault removes a vault with its policies and configs, reporting whether it existed.
	DeleteVault(ctx context.Context, sub, rg, name string) (bool, error)
	// ListVaultsByResourceGroup returns every vault in the group, sorted by name.
	ListVaultsByResourceGroup(ctx context.Context, sub, rg string) ([]Vault, error)
	// ListVaultsBySubscription returns every vault in the subscription, sorted by name.
	ListVaultsBySubscription(ctx context.Context, sub string) ([]Vault, error)
	// PurgeResourceGroup deletes every vault, policy and config under sub/rg.
	PurgeResourceGroup(ctx context.Context, sub, rg string) error
	// GetVaultConfig returns the vault's backup config, with soft-delete on until it is set.
	GetVaultConfig(ctx context.Context, sub, rg, vault string) (Config, error)
	// UpdateVaultConfig merges the supplied properties onto the vault's backup config (its defaults when unset).
	// Both the ARM PUT and PATCH map here: real Azure treats each as an update of
	// the security config.
	UpdateVaultConfig(ctx context.Context, sub, rg, vault string, props json.RawMessage) (Config, error)
	// GetStorageConfig returns the vault's backup storage config, geo-redundant until it is set.
	GetStorageConfig(ctx context.Context, sub, rg, vault string) (Config, error)
	// UpdateStorageConfig merges the supplied properties onto the vault's storage config.
	// Real ARM locks the storage type once protected items exist; the emulator
	// models no protected items (data plane, deferred), so the storage type is
	// always changeable.
	UpdateStorageConfig(ctx context.Context, sub, rg, vault string, props json.RawMessage) (Config, error)
	// CreateOrUpdatePolicy creates or updates a backup policy under its parent vault.
	// The parent vault must exist: otherwise it returns a NotFound error. The etag
	// is minted once at create and preserved across updates. It returns the stored
	// policy and whether it was newly created.
	CreateOrUpdatePolicy(
		ctx context.Context, sub, rg, vault, name string, props json.RawMessage,
	) (BackupPolicy, bool, error)
	// GetPolicy returns the named policy, or a NotFound error.
	GetPolicy(ctx context.Context, sub, rg, vault, name string) (BackupPolicy, error)
	// DeletePolicy removes the named policy, reporting whether it existed.
	// In real Azure a policy bound to a protected item cannot be deleted; the
	// emulator does not model protected items (data plane, deferred), so a policy
	// is always deletable.
	DeletePolicy(ctx context.Context, sub, rg, vault, name string) (bool, error)
	// ListPolicies returns every backup policy under a vault, sorted by name.
	ListPolicies(ctx context.Context, sub, rg, vault string) ([]BackupPolicy, error)
}

// ManagedIdentity is a vault's top-level managed identity. For a system-assigned
// identity the PrincipalID/TenantID are synthesized once (as Azure mints them on
// assignment) and stay stable; UserAssignedIDs holds the assigned user-identity
// resource ids, whose per-identity principal/client ids are synthesized on the
// wire.
type ManagedIdentity struct {
	Type            string   `json:"type"`
	PrincipalID     string   `json:"principalId,omitempty"`
	TenantID        string   `json:"tenantId,omitempty"`
	UserAssignedIDs []string `json:"userAssignedIds,omitempty"`
}

// Vault is a stored Microsoft.RecoveryServices/vaults resource. Subscription,
// ResourceGroup and Name preserve the caller's casing; the computed fields are
// minted at create and never regenerated on a read. Properties holds the
// writable vault properties block and round-trips verbatim.
type Vault struct {
	Subscription  string            `json:"subscription"`
	ResourceGroup string            `json:"resourceGroup"`
	Name          string            `json:"name"`
	Location      string            `json:"location"`
	Tags          map[string]string `json:"tags,omitempty"`

	SkuName  string           `json:"skuName"`
	SkuTier  string           `json:"skuTier,omitempty"`
	Identity *ManagedIdentity `json:"identity,omitempty"`

	Properties json.RawMessage `json:"properties,omitempty"`

	// Computed, stable fields.
	ProvisioningState string `json:"provisioningState"`
	Etag              string `json:"etag"`
}

// ARMID returns the fully-qualified ARM resource id of the vault.
func (v *Vault) ARMID() string {
	return idgen.AzureID(v.Subscription, v.ResourceGroup, ProviderNamespace, VaultType, v.Name)
}

// VaultInput carries the mutable fields of a vault create/update request. A nil
// pointer/map means "not supplied": on a PATCH the stored value is preserved, so
// the request overlays only what it names.
type VaultInput struct {
	Tags       map[string]string
	SkuName    *string
	SkuTier    *string
	Identity   *ManagedIdentity
	Properties json.RawMessage
}
