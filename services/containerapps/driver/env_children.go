package driver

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
