package driver

import (
	"context"
	"time"

	"github.com/stackshy/cloudemu/v2/services/scope"
)

// KVVaultSKU is the ARM Key Vault SKU. Family is always "A"; Name is the tier
// ("standard" or "premium").
type KVVaultSKU struct {
	Family string
	Name   string
}

// KVAccessPermissions are the object-level permissions granted to one access
// policy entry (the classic, non-RBAC authorization model).
type KVAccessPermissions struct {
	Keys         []string
	Secrets      []string
	Certificates []string
	Storage      []string
}

// KVAccessPolicy is one entry of a vault's classic access-policy list, granting
// a principal (ObjectID under TenantID) the listed object permissions.
type KVAccessPolicy struct {
	TenantID string
	ObjectID string
	// ApplicationID is the optional compound-identity application; with
	// TenantID and ObjectID it identifies the entry.
	ApplicationID string
	Permissions   KVAccessPermissions
}

// KVAccessPolicyUpdateKind is the operation of a vaults/{v}/accessPolicies/
// {kind} update (Vaults.UpdateAccessPolicy).
type KVAccessPolicyUpdateKind string

// Access-policy update kinds.
const (
	KVAccessPolicyAdd     KVAccessPolicyUpdateKind = "add"
	KVAccessPolicyReplace KVAccessPolicyUpdateKind = "replace"
	KVAccessPolicyRemove  KVAccessPolicyUpdateKind = "remove"
)

// KVVaultProperties are the ARM vault properties (Microsoft.KeyVault/vaults).
// Pointer bools distinguish "unset" (nil, omitted from the response) from an
// explicit false, matching how the SDK round-trips the flags.
type KVVaultProperties struct {
	TenantID                     string
	SKU                          KVVaultSKU
	AccessPolicies               []KVAccessPolicy
	EnableRbacAuthorization      *bool
	EnabledForDeployment         *bool
	EnabledForDiskEncryption     *bool
	EnabledForTemplateDeployment *bool
	EnableSoftDelete             *bool
	SoftDeleteRetentionInDays    int
	EnablePurgeProtection        *bool
	PublicNetworkAccess          string
	// CreateMode is the create-time-only ARM createMode: "default" (or empty)
	// creates a vault, "recover" restores the soft-deleted vault of that name.
	// It is never stored or returned.
	CreateMode string
	// VaultURI is the vault's data-plane endpoint. Left empty on input; the
	// provider derives a stable {name}.vault.azure.net value.
	VaultURI string
}

// KVVaultConfig is the CreateOrUpdateVault input. Scope carries the request's
// subscription and resource group.
type KVVaultConfig struct {
	Name       string
	Location   string
	Scope      scope.Scope
	Tags       map[string]string
	Properties KVVaultProperties
}

// KVVaultInfo is one stored ARM vault.
type KVVaultInfo struct {
	Name       string
	Location   string
	Scope      scope.Scope
	Tags       map[string]string
	Properties KVVaultProperties
}

// KVCreateModeRecover is the createMode that recovers a soft-deleted vault.
const KVCreateModeRecover = "recover"

// AzureReasonDeletedButRecoverable is the reason of a create whose name still
// belongs to a soft-deleted object.
const AzureReasonDeletedButRecoverable = "ObjectIsDeletedButRecoverable"

// KVDeletedVault is a soft-deleted vault (Microsoft.KeyVault/deletedVaults),
// held until it is recovered or purged. Vault.Properties carries the vault's
// purge-protection setting.
type KVDeletedVault struct {
	Vault              KVVaultInfo
	DeletionDate       time.Time
	ScheduledPurgeDate time.Time
}

// KVNameAvailability is the result of a vault name check
// (Microsoft.KeyVault/checkNameAvailability). Reason is AccountNameInvalid or
// AlreadyExists and is empty when the name is available.
type KVNameAvailability struct {
	Available bool
	Reason    string
	Message   string
}

// KeyVaultVaults is the Azure Key Vault control-plane (ARM) surface
// (Microsoft.KeyVault/vaults), kept off the shared Secrets interface as a
// type-asserted optional interface, so only the Azure provider models the vault
// resource-manager lifecycle. It is distinct from the data-plane
// KeyVaultSecrets/KeyVaultKeys/KeyVaultCertificates surfaces, which manage the
// objects stored inside a vault rather than the vault resource itself.
type KeyVaultVaults interface {
	// CreateOrUpdateVault creates a vault, or replaces the properties/tags of an
	// existing one (ARM PUT semantics). Vault names are globally unique. A name
	// that is soft-deleted fails with AlreadyExists unless Properties.CreateMode
	// is KVCreateModeRecover, which restores that vault and its contents (NotFound
	// when nothing of that name is soft-deleted).
	CreateOrUpdateVault(ctx context.Context, cfg KVVaultConfig) (*KVVaultInfo, error)
	// GetVaultInScope returns the vault when it lives in the resource group.
	GetVaultInScope(ctx context.Context, name string, in scope.Scope) (*KVVaultInfo, error)
	// UpdateVaultInScope is UpdateVault for a vault of the resource group.
	UpdateVaultInScope(ctx context.Context, name string, in scope.Scope, mutate func(*KVVaultInfo) error) (*KVVaultInfo, error)
	// AccessPolicyVault returns the vault of the resource group whose access
	// policies a request changes, and what the kind the request spells means.
	AccessPolicyVault(ctx context.Context, name string, in scope.Scope, kind string) (*KVVaultInfo, KVAccessPolicyUpdateKind, error)
	// SoftDeletedVaultError is the answer to a data-plane call to a soft-deleted
	// vault.
	SoftDeletedVaultError(name string) error
	// CheckDeletedManagedHSM reports whether a Managed HSM of that name is
	// soft-deleted: none is modeled, so it answers NotFound.
	CheckDeletedManagedHSM(ctx context.Context, name string) error
	// GetVault returns the vault by name, regardless of scope.
	GetVault(ctx context.Context, name string) (*KVVaultInfo, error)
	// ListVaults returns the vaults visible under the given scope filter (a zero
	// filter lists every vault).
	ListVaults(ctx context.Context, filter scope.Scope) ([]KVVaultInfo, error)
	// DeleteVault soft-deletes a vault by name: it leaves the live set and
	// becomes a deleted vault, with its contents, until recovered or purged.
	DeleteVault(ctx context.Context, name string) error
	// GetDeletedVault returns the soft-deleted vault in the subscription and
	// location, or NotFound.
	GetDeletedVault(ctx context.Context, subscription, location, name string) (*KVDeletedVault, error)
	// ListDeletedVaults returns the subscription's soft-deleted vaults, ordered
	// by name.
	ListDeletedVaults(ctx context.Context, subscription string) ([]KVDeletedVault, error)
	// IsVaultSoftDeleted reports whether the vault name is soft-deleted, so
	// its data plane must answer as a vault that does not exist.
	IsVaultSoftDeleted(name string) bool
	// PurgeDeletedVault permanently removes a soft-deleted vault and its
	// contents. A vault with purge protection fails with FailedPrecondition
	// until its scheduled purge date.
	PurgeDeletedVault(ctx context.Context, subscription, location, name string) error
	// UpdateVault atomically applies mutate to a copy of the stored vault
	// (ARM PATCH). The server-side property defaults are re-applied; if
	// mutate returns an error the vault is unchanged.
	UpdateVault(ctx context.Context, name string, mutate func(*KVVaultInfo) error) (*KVVaultInfo, error)
	// UpdateVaultAccessPolicies atomically adds, replaces or removes access
	// policy entries and returns the vault's resulting list. Entries match on
	// (TenantID, ObjectID, ApplicationID); nothing else on the vault changes.
	UpdateVaultAccessPolicies(ctx context.Context, name string, kind KVAccessPolicyUpdateKind,
		entries []KVAccessPolicy) ([]KVAccessPolicy, error)
	// CheckVaultNameAvailability reports whether a vault name is valid and
	// unused. A live or soft-deleted vault of that name makes it unavailable.
	CheckVaultNameAvailability(ctx context.Context, name string) KVNameAvailability
	// CheckManagedHSMNameAvailability does the same for a Managed HSM name.
	// Managed HSMs are not modeled, so a well-formed name is always available.
	CheckManagedHSMNameAvailability(ctx context.Context, name string) KVNameAvailability
}
