package driver

import (
	"context"
)

// EnvironmentChildren manages the Dapr components and the storages of an
// environment.
type EnvironmentChildren interface {
	// PutDaprComponent creates or replaces a Dapr component. componentType and
	// version are required, as in real Azure.
	PutDaprComponent(
		ctx context.Context, sub, rg, env string, c *DaprComponent,
	) (DaprComponent, error)
	// GetDaprComponent returns a Dapr component with its secret values intact;
	// the wire layer masks them on GET.
	GetDaprComponent(ctx context.Context, sub, rg, env, name string) (DaprComponent, error)
	// DeleteDaprComponent removes a Dapr component, reporting whether it existed.
	DeleteDaprComponent(ctx context.Context, sub, rg, env, name string) (bool, error)
	// ListDaprComponents returns the environment's Dapr components by name.
	ListDaprComponents(ctx context.Context, sub, rg, env string) ([]DaprComponent, error)
	// PutEnvStorage creates or replaces an environment storage. accessMode is
	// ReadOnly or ReadWrite, as in real Azure.
	PutEnvStorage(ctx context.Context, sub, rg, env string, s *EnvStorage) (EnvStorage, error)
	// GetEnvStorage returns an environment storage, account key included; the
	// wire layer never returns the key.
	GetEnvStorage(ctx context.Context, sub, rg, env, name string) (EnvStorage, error)
	// DeleteEnvStorage removes an environment storage, reporting whether it existed.
	DeleteEnvStorage(ctx context.Context, sub, rg, env, name string) (bool, error)
	// ListEnvStorages returns the environment's storages by name.
	ListEnvStorages(ctx context.Context, sub, rg, env string) ([]EnvStorage, error)
}

// DaprMetadata is one name/value pair of a Dapr component; SecretRef names a
// component secret instead of an inline value.
type DaprMetadata struct {
	Name      string `json:"name"`
	Value     string `json:"value,omitempty"`
	SecretRef string `json:"secretRef,omitempty"`
}

// DaprSecret is one secret a Dapr component carries.
type DaprSecret struct {
	Name        string `json:"name"`
	Value       string `json:"value,omitempty"`
	KeyVaultURL string `json:"keyVaultUrl,omitempty"`
	Identity    string `json:"identity,omitempty"`
}

// DaprComponent is a managedEnvironments/{e}/daprComponents/{n} resource. The
// JSON names are the ARM properties names.
type DaprComponent struct {
	Name                 string         `json:"-"`
	ComponentType        string         `json:"componentType"`
	Version              string         `json:"version"`
	IgnoreErrors         bool           `json:"ignoreErrors"`
	InitTimeout          string         `json:"initTimeout,omitempty"`
	SecretStoreComponent string         `json:"secretStoreComponent,omitempty"`
	Metadata             []DaprMetadata `json:"metadata,omitempty"`
	Secrets              []DaprSecret   `json:"secrets,omitempty"`
	Scopes               []string       `json:"scopes,omitempty"`
}

// AzureFileStorage is the Azure Files share an environment storage mounts.
type AzureFileStorage struct {
	AccountName string `json:"accountName"`
	AccountKey  string `json:"accountKey,omitempty"`
	ShareName   string `json:"shareName"`
	AccessMode  string `json:"accessMode"`
}

// EnvStorage is a managedEnvironments/{e}/storages/{n} resource.
type EnvStorage struct {
	Name      string            `json:"-"`
	AzureFile *AzureFileStorage `json:"azureFile,omitempty"`
}
