// Package driver defines the contract for Azure SQL virtual machines
// (Microsoft.SqlVirtualMachine/sqlVirtualMachines): the SQL management record of
// a compute VM. The VM itself belongs to the compute driver.
//
// SQL virtual machines are Azure-only, so AWS and GCP have no counterpart. A get
// of a missing record returns NotFound. A delete reports whether it existed,
// because ARM answers the delete of an absent resource with success.
package driver

import (
	"context"
	"encoding/json"
)

const (
	// ProviderNamespace and ResourceType are the canonical ARM provider namespace
	// and type segment, used when composing a record's fully-qualified id with the
	// casing real Azure emits.
	ProviderNamespace = "Microsoft.SqlVirtualMachine"
	ResourceType      = "sqlVirtualMachines"
)

// SQLVirtualMachines manages the SQL virtual machine records.
//
//cloudemu:primary
type SQLVirtualMachines interface {
	// CreateOrUpdate creates a new SQL virtual machine or replaces an existing one (ARM PUT is a full replace).
	// virtualMachineResourceId is required; the provisioning state settles to
	// Succeeded immediately, and the two documented defaults are filled in when
	// the caller omits them. It returns the stored record and whether it was newly
	// created.
	CreateOrUpdate(ctx context.Context, sub, rg, name string, in *Input) (Record, bool, error)
	// Get returns the SQL virtual machine, or a NotFound error.
	Get(ctx context.Context, sub, rg, name string) (Record, error)
	// UpdateTags replaces the record's whole tag set and leaves the properties untouched.
	// ARM PATCH UpdateTags is not a merge: a nil or empty map clears every tag.
	// Updating a missing record is a NotFound error.
	UpdateTags(ctx context.Context, sub, rg, name string, tags map[string]string) (Record, error)
	// Delete removes the SQL virtual machine, reporting whether it existed.
	// The paired compute VM is a separate resource and is left untouched.
	Delete(ctx context.Context, sub, rg, name string) (bool, error)
	// ListByResourceGroup returns every SQL virtual machine in the resource group, sorted by name.
	ListByResourceGroup(ctx context.Context, sub, rg string) ([]Record, error)
	// ListBySubscription returns every SQL virtual machine in the subscription, sorted by name.
	ListBySubscription(ctx context.Context, sub string) ([]Record, error)
	// PurgeResourceGroup deletes every record under sub/rg.
	PurgeResourceGroup(ctx context.Context, sub, rg string) error
}

// Properties holds the SQL-virtual-machine properties block. The scalar fields
// real callers set (and read back) are modeled explicitly; the nested
// configuration objects (storage, patching, backup, server configuration,
// assessment, identity) round-trip verbatim as raw JSON so the full request
// shape survives without hand-modeling every setting.
type Properties struct {
	VirtualMachineResourceID string `json:"virtualMachineResourceId,omitempty"`
	SQLServerLicenseType     string `json:"sqlServerLicenseType,omitempty"`
	SQLManagement            string `json:"sqlManagement,omitempty"`
	SQLImageSku              string `json:"sqlImageSku,omitempty"`
	SQLImageOffer            string `json:"sqlImageOffer,omitempty"`
	OSType                   string `json:"osType,omitempty"`
	LeastPrivilegeMode       string `json:"leastPrivilegeMode,omitempty"`
	EnableAutomaticUpgrade   *bool  `json:"enableAutomaticUpgrade,omitempty"`
	ProvisioningState        string `json:"provisioningState,omitempty"`

	AutoBackupSettings                     json.RawMessage `json:"autoBackupSettings,omitempty"`
	AutoPatchingSettings                   json.RawMessage `json:"autoPatchingSettings,omitempty"`
	KeyVaultCredentialSettings             json.RawMessage `json:"keyVaultCredentialSettings,omitempty"`
	StorageConfigurationSettings           json.RawMessage `json:"storageConfigurationSettings,omitempty"`
	ServerConfigurationsManagementSettings json.RawMessage `json:"serverConfigurationsManagementSettings,omitempty"`
	AssessmentSettings                     json.RawMessage `json:"assessmentSettings,omitempty"`
	VirtualMachineIdentitySettings         json.RawMessage `json:"virtualMachineIdentitySettings,omitempty"`
}

// Record is a stored SQL virtual machine. Subscription, ResourceGroup and Name
// preserve the caller's original casing for the response id.
type Record struct {
	Subscription  string            `json:"subscription"`
	ResourceGroup string            `json:"resourceGroup"`
	Name          string            `json:"name"`
	Location      string            `json:"location"`
	Tags          map[string]string `json:"tags,omitempty"`
	Properties    Properties        `json:"properties"`
}

// ARMID returns the fully-qualified ARM resource id for the record.
func (r *Record) ARMID() string {
	return "/subscriptions/" + r.Subscription +
		"/resourceGroups/" + r.ResourceGroup +
		"/providers/" + ProviderNamespace +
		"/" + ResourceType +
		"/" + r.Name
}

// Input carries the mutable fields of a create-or-update request. A PUT is a
// full replace: every field on the stored record is taken from Input.
type Input struct {
	Location   string
	Tags       map[string]string
	Properties Properties
}
