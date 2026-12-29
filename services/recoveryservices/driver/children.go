package driver

import (
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
)

const (
	// PolicySegment is the ARM backup-policies child-collection segment.
	PolicySegment = "backuppolicies"
	// ConfigSegment is the ARM backup vault-config child segment (the soft-delete
	// / security config, a singleton per vault).
	ConfigSegment = "backupconfig"
	// StorageConfigSegment is the ARM backup storage-config child segment (the
	// storage-redundancy config, a singleton per vault).
	StorageConfigSegment = "backupstorageconfig"
)

// BackupPolicy is a stored .../vaults/backupPolicies child. Its Properties block
// (backupManagementType, schedulePolicy, retentionPolicy, …) is held as raw JSON
// and round-trips verbatim, so the caller reads back exactly the policy it sent.
// Etag is minted once at create and stays stable.
type BackupPolicy struct {
	Subscription  string          `json:"subscription"`
	ResourceGroup string          `json:"resourceGroup"`
	VaultName     string          `json:"vaultName"`
	Name          string          `json:"name"`
	Properties    json.RawMessage `json:"properties,omitempty"`
	Etag          string          `json:"etag"`
}

// ARMID returns the fully-qualified ARM resource id of the policy, nested under
// its parent vault (.../vaults/{vault}/backupPolicies/{name}).
func (p *BackupPolicy) ARMID() string {
	return vaultResourceID(p.Subscription, p.ResourceGroup, p.VaultName) + "/backupPolicies/" + p.Name
}

// ARMType returns the policy's ARM resource type.
func (*BackupPolicy) ARMType() string {
	return ProviderNamespace + "/" + VaultType + "/backupPolicies"
}

// Config is a stored per-vault configuration singleton, either the
// BackupResourceVaultConfig (soft-delete / security, Kind==ConfigSegment) or the
// BackupResourceStorageConfig (storage redundancy, Kind==StorageConfigSegment).
// The two share an identical shape, so one type and one store back both; Kind
// selects the ARM id/name/type on the wire. Its Properties block round-trips
// verbatim.
type Config struct {
	Subscription  string          `json:"subscription"`
	ResourceGroup string          `json:"resourceGroup"`
	VaultName     string          `json:"vaultName"`
	Kind          string          `json:"kind"`
	Properties    json.RawMessage `json:"properties,omitempty"`
	Etag          string          `json:"etag"`
}

// ARMID returns the fully-qualified ARM resource id of the config singleton,
// keyed off its Kind (.../backupconfig/vaultconfig or
// .../backupstorageconfig/vaultstorageconfig).
func (c *Config) ARMID() string {
	base := vaultResourceID(c.Subscription, c.ResourceGroup, c.VaultName)
	if c.Kind == StorageConfigSegment {
		return base + "/backupstorageconfig/vaultstorageconfig"
	}

	return base + "/backupconfig/vaultconfig"
}

// vaultResourceID returns a vault's ARM resource id with the caller's casing
// preserved (unlike vaultKey, which lower-cases for storage).
func vaultResourceID(sub, rg, vault string) string {
	return idgen.AzureID(sub, rg, ProviderNamespace, VaultType, vault)
}
