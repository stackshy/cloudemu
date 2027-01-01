package driver

import (
	"context"
	"encoding/json"
)

// UCStorage manages the storage credentials, external locations and volumes of
// the metastore that a workspace is assigned to. In a workspace without a
// metastore every call is NotFound with ReasonMetastoreDoesNotExist.
// It is an optional capability of a DataPlane, found by type assertion.
type UCStorage interface {
	CreateStorageCredential(ctx context.Context, workspaceID string, cfg StorageCredentialConfig) (*StorageCredential, error)
	GetStorageCredential(ctx context.Context, workspaceID, name string) (*StorageCredential, error)
	ListStorageCredentials(ctx context.Context, workspaceID string) ([]StorageCredential, error)
	UpdateStorageCredential(ctx context.Context, workspaceID, name string, upd StorageCredentialUpdate) (*StorageCredential, error)
	// DeleteStorageCredential deletes a credential. One that external locations
	// use is FailedPrecondition unless force is set.
	DeleteStorageCredential(ctx context.Context, workspaceID, name string, force bool) error

	CreateExternalLocation(ctx context.Context, workspaceID string, cfg ExternalLocationConfig) (*ExternalLocation, error)
	GetExternalLocation(ctx context.Context, workspaceID, name string) (*ExternalLocation, error)
	ListExternalLocations(ctx context.Context, workspaceID string) ([]ExternalLocation, error)
	UpdateExternalLocation(ctx context.Context, workspaceID, name string, upd ExternalLocationUpdate) (*ExternalLocation, error)
	DeleteExternalLocation(ctx context.Context, workspaceID, name string) error

	CreateVolume(ctx context.Context, workspaceID string, cfg VolumeConfig) (*Volume, error)
	GetVolume(ctx context.Context, workspaceID, fullName string) (*Volume, error)
	// ListVolumes lists the volumes of a catalog and schema; "" is any.
	ListVolumes(ctx context.Context, workspaceID, catalog, schema string) ([]Volume, error)
	UpdateVolume(ctx context.Context, workspaceID, fullName string, upd VolumeUpdate) (*Volume, error)
	DeleteVolume(ctx context.Context, workspaceID, fullName string) error
}

// StorageCredentialConfig describes a new storage credential. The identities
// are JSON objects, kept as they were sent.
type StorageCredentialConfig struct {
	Name                  string
	Comment               string
	ReadOnly              bool
	AzureManagedIdentity  json.RawMessage `json:",omitempty"`
	AzureServicePrincipal json.RawMessage `json:",omitempty"`
}

// StorageCredentialUpdate changes the fields that are not nil.
type StorageCredentialUpdate struct {
	NewName               *string
	Comment               *string
	Owner                 *string
	IsolationMode         *string
	ReadOnly              *bool
	AzureManagedIdentity  json.RawMessage `json:",omitempty"`
	AzureServicePrincipal json.RawMessage `json:",omitempty"`
}

// StorageCredential is an identity that reaches cloud storage.
type StorageCredential struct {
	StorageCredentialConfig
	ID            string
	MetastoreID   string
	IsolationMode string
	Audit
}

// ExternalLocationConfig describes a new external location.
type ExternalLocationConfig struct {
	Name             string
	URL              string
	CredentialName   string
	Comment          string
	ReadOnly         bool
	Fallback         bool
	EnableFileEvents bool
}

// ExternalLocationUpdate changes the fields that are not nil.
type ExternalLocationUpdate struct {
	NewName          *string
	URL              *string
	CredentialName   *string
	Comment          *string
	Owner            *string
	IsolationMode    *string
	ReadOnly         *bool
	Fallback         *bool
	EnableFileEvents *bool
}

// ExternalLocation is a storage path with the credential that reaches it.
type ExternalLocation struct {
	ExternalLocationConfig
	CredentialID  string
	MetastoreID   string
	IsolationMode string
	Audit
}

// VolumeConfig describes a new volume.
type VolumeConfig struct {
	Name            string
	CatalogName     string
	SchemaName      string
	VolumeType      string
	StorageLocation string
	Comment         string
}

// VolumeUpdate changes the fields that are not nil.
type VolumeUpdate struct {
	NewName *string
	Comment *string
	Owner   *string
}

// Volume is a volume of a schema.
type Volume struct {
	VolumeConfig
	ID          string
	MetastoreID string
	Audit
}

// FullName returns "catalog.schema.volume".
func (v *Volume) FullName() string { return v.CatalogName + "." + v.SchemaName + "." + v.Name }
