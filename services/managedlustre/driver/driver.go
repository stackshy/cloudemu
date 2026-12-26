// Package driver defines the contract for Azure Managed Lustre
// (Microsoft.StorageCache/amlFilesystems): the ARM control plane of the file
// systems and their archive actions.
//
// Managed Lustre is Azure-only, so AWS and GCP have no counterpart. A get of a
// missing file system returns NotFound. A delete reports whether it existed,
// because ARM answers the delete of an absent resource with success.
package driver

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
)

const (
	// ProviderNamespace is the ARM provider namespace.
	ProviderNamespace = "Microsoft.StorageCache"
	// ResourceType is the ARM resource type segment.
	ResourceType = "amlFilesystems"
	// lustreVersion is the reported Lustre software version (matches real Azure).
	lustreVersion = "2.15.0"
)

// ManagedLustre manages the Lustre file systems.
//
//cloudemu:primary
type ManagedLustre interface {
	// CreateOrUpdate creates a new amlFilesystem or updates an existing one.
	// Computed fields (mgsAddress, cluster uuid, throughput, identity ids) are
	// minted once at create and preserved across updates so they stay stable.
	// Location is immutable and preserved on update. It returns the stored
	// resource and whether it was newly created.
	CreateOrUpdate(
		ctx context.Context, sub, rg, name, location string, in *Input,
	) (AmlFilesystem, bool, error)
	// Get returns the resource, or a NotFound error.
	Get(ctx context.Context, sub, rg, name string) (AmlFilesystem, error)
	// Delete removes the resource, reporting whether it existed.
	Delete(ctx context.Context, sub, rg, name string) (bool, error)
	// Archive records a synchronous HSM archive of filesystemPath.
	// Real Azure runs this as a background HSM job; the emulator completes it
	// immediately, leaving a Completed archiveStatus entry. filesystemPath
	// defaults to "/" (archive all). Archive requires HSM settings to be
	// configured, matching real Azure.
	Archive(ctx context.Context, sub, rg, name, filesystemPath string) error
	// CancelArchive cancels an in-progress archive, leaving a Canceled archiveStatus entry.
	// Like Archive it requires HSM settings to be configured.
	CancelArchive(ctx context.Context, sub, rg, name string) error
	// ListByResourceGroup returns every resource in the group, sorted by name.
	ListByResourceGroup(ctx context.Context, sub, rg string) ([]AmlFilesystem, error)
	// ListBySubscription returns every resource in the subscription, sorted by name.
	ListBySubscription(ctx context.Context, sub string) ([]AmlFilesystem, error)
	// PurgeResourceGroup deletes every amlFilesystem under sub/rg, so a resource-group delete cascades into its file systems.
	PurgeResourceGroup(ctx context.Context, sub, rg string) error
}

// Sku is the pricing tier of an amlFilesystem. Only Name is carried; real Azure
// echoes just {name} (e.g. AMLFS-Durable-Premium-250).
type Sku struct {
	Name string `json:"name"`
}

// UserAssignedValue is the pair of ids Azure mints for a user-assigned identity
// once it is attached to a resource.
type UserAssignedValue struct {
	PrincipalID string `json:"principalId"`
	ClientID    string `json:"clientId"`
}

// Identity is a managed identity attached to an amlFilesystem. Managed Lustre
// supports only UserAssigned (or None); the user-assigned ids are minted on
// assignment and stored so they stay stable.
type Identity struct {
	Type         string                       `json:"type"`
	TenantID     string                       `json:"tenantId,omitempty"`
	UserAssigned map[string]UserAssignedValue `json:"userAssignedIdentities,omitempty"`
}

// MaintenanceWindow is the start of the weekly 30-minute maintenance window.
type MaintenanceWindow struct {
	DayOfWeek    string `json:"dayOfWeek"`
	TimeOfDayUTC string `json:"timeOfDayUTC"`
}

// HsmSettings are the hydrate/archive blob-container settings.
type HsmSettings struct {
	Container             string   `json:"container,omitempty"`
	ImportPrefix          string   `json:"importPrefix,omitempty"`
	LoggingContainer      string   `json:"loggingContainer,omitempty"`
	ImportPrefixesInitial []string `json:"importPrefixesInitial,omitempty"`
}

// ArchiveStatus is the status of a single archive operation.
type ArchiveStatus struct {
	State              string `json:"state,omitempty"`
	LastStartedTime    string `json:"lastStartedTime,omitempty"`
	LastCompletionTime string `json:"lastCompletionTime,omitempty"`
	PercentComplete    int    `json:"percentComplete,omitempty"`
	ErrorCode          string `json:"errorCode,omitempty"`
	ErrorMessage       string `json:"errorMessage,omitempty"`
}

// Archive is one archive-status entry under hsm.archiveStatus.
type Archive struct {
	FilesystemPath string        `json:"filesystemPath,omitempty"`
	Status         ArchiveStatus `json:"status"`
}

// KeyVaultKeyReference locates a customer-managed encryption key in Key Vault.
type KeyVaultKeyReference struct {
	KeyURL      string `json:"keyUrl,omitempty"`
	SourceVault string `json:"sourceVault,omitempty"`
}

// EncryptionSettings carry the optional customer-managed key configuration.
type EncryptionSettings struct {
	KeyEncryptionKey *KeyVaultKeyReference `json:"keyEncryptionKey,omitempty"`
}

// AmlFilesystem is a stored Microsoft.StorageCache/amlFilesystems resource.
// Subscription, ResourceGroup and Name preserve the caller's casing; the
// computed fields are minted at create and preserved across updates.
type AmlFilesystem struct {
	Subscription  string            `json:"subscription"`
	ResourceGroup string            `json:"resourceGroup"`
	Name          string            `json:"name"`
	Location      string            `json:"location"`
	Tags          map[string]string `json:"tags,omitempty"`
	Sku           *Sku              `json:"sku,omitempty"`
	Identity      *Identity         `json:"identity,omitempty"`
	Zones         []string          `json:"zones,omitempty"`

	// Writable properties.
	StorageCapacityTiB float64             `json:"storageCapacityTiB"`
	FilesystemSubnet   string              `json:"filesystemSubnet,omitempty"`
	MaintenanceWindow  *MaintenanceWindow  `json:"maintenanceWindow,omitempty"`
	Hsm                *HsmSettings        `json:"hsm,omitempty"`
	Encryption         *EncryptionSettings `json:"encryptionSettings,omitempty"`

	// Computed, stable fields.
	ProvisioningState         string    `json:"provisioningState"`
	MgsAddress                string    `json:"mgsAddress"`
	ThroughputProvisionedMBps int       `json:"throughputProvisionedMBps"`
	ClusterUUID               string    `json:"clusterUuid"`
	ArchiveStatus             []Archive `json:"archiveStatus,omitempty"`
}

// ARMID returns the fully-qualified ARM resource id.
func (s *AmlFilesystem) ARMID() string {
	return idgen.AzureID(s.Subscription, s.ResourceGroup, ProviderNamespace, ResourceType, s.Name)
}

// MountCommand is the recommended Lustre mount command, deterministic from the
// MGS address.
func (s *AmlFilesystem) MountCommand() string {
	return "mount -t lustre " + s.MgsAddress + "@tcp:/lustrefs /lustre/lustrefs"
}

// LustreVersion returns the reported Lustre software version.
func (*AmlFilesystem) LustreVersion() string { return lustreVersion }

// Input carries the mutable fields of a create/update request. Pointer/slice
// fields distinguish "not supplied" (nil, preserve existing) from an explicit
// value, so a PATCH overlays only what it names.
type Input struct {
	Tags               map[string]string
	Sku                *Sku
	Identity           *Identity
	Zones              []string
	StorageCapacityTiB *float64
	FilesystemSubnet   *string
	MaintenanceWindow  *MaintenanceWindow
	Hsm                *HsmSettings
	Encryption         *EncryptionSettings
}
