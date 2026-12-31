package driver

import "context"

// OCISecretSpec describes a secret to create in an OCI vault.
type OCISecretSpec struct {
	CompartmentID string
	VaultID       string
	// KeyID is the master encryption key the secret is encrypted under. OCI
	// requires one.
	KeyID       string
	Name        string
	Description string
	Content     []byte
	// ContentName labels the first version; OCI's secretContent.name.
	ContentName  string
	FreeformTags map[string]string
	// ContentType is the type of the content. Empty is BASE64, the only one OCI has.
	ContentType string
	// Unsupported names the fields of the request that CloudEmu does not model.
	// A request with one is refused.
	Unsupported []string
}

// OCISecretUpdate carries the mutable fields of a secret. A nil field leaves the
// stored value alone.
type OCISecretUpdate struct {
	Description *string
	// CurrentVersionNumber promotes an existing version to CURRENT, which is
	// how OCI finishes a rotation staged as PENDING.
	CurrentVersionNumber *int64
	// Content adds a new version, entering Stage.
	Content     []byte
	ContentName string
	Stage       string
	// ContentGiven distinguishes an update carrying empty content from one
	// carrying none, so an empty secret value is storable.
	ContentGiven bool
	FreeformTags map[string]string
	// IfMatch, when set, must equal the stored etag.
	IfMatch string
	// ContentType is the type of the content. Empty is BASE64, the only one OCI has.
	ContentType string
	// KeyID is a new key for the secret, whose key is fixed when it is made.
	KeyID string
	// Unsupported names the fields of the request that CloudEmu does not model.
	// A request with one is refused.
	Unsupported []string
}

// OCISecretInfo describes a secret as the OCI Vault API reports it.
type OCISecretInfo struct {
	ID                   string
	CompartmentID        string
	VaultID              string
	KeyID                string
	Name                 string
	Description          string
	LifecycleState       string
	CurrentVersionNumber int64
	TimeCreated          string
	TimeOfDeletion       string
	Etag                 string
	FreeformTags         map[string]string
}

// OCISecretVersionInfo describes one version of a secret, without its content.
type OCISecretVersionInfo struct {
	SecretID string
	// CompartmentID is the compartment of the secret.
	CompartmentID  string
	VersionNumber  int64
	Name           string
	Stages         []string
	TimeCreated    string
	TimeOfDeletion string
	Etag           string
}

// OCISecretBundle is a secret version together with its content, which is what
// the secret-retrieval data plane serves.
type OCISecretBundle struct {
	SecretID       string
	VersionNumber  int64
	VersionName    string
	Stages         []string
	Content        []byte
	TimeCreated    string
	TimeOfDeletion string
	Etag           string
}

// OCIBundleSelector picks the version a bundle read returns. At most one field
// may be set; none means the CURRENT version.
type OCIBundleSelector struct {
	VersionNumber *int64
	VersionName   string
	Stage         string
}

// OCISecrets is an optional capability: secrets as OCI Vault models them. The
// portable interface keys secrets by name, lists them unscoped and deletes them
// outright. OCI addresses them by OCID, scopes them to a compartment and a
// vault, only ever schedules a deletion, and stages each version CURRENT,
// PENDING, PREVIOUS or DEPRECATED. providers/oci/vault implements it.
type OCISecrets interface {
	CreateOCISecret(ctx context.Context, spec *OCISecretSpec) (*OCISecretInfo, error)
	GetOCISecret(ctx context.Context, id string) (*OCISecretInfo, error)
	// ListOCISecrets lists the secrets of a compartment. An empty vaultID or
	// name does not filter.
	ListOCISecrets(ctx context.Context, compartmentID, vaultID, name string) ([]OCISecretInfo, error)
	UpdateOCISecret(ctx context.Context, id string, upd *OCISecretUpdate) (*OCISecretInfo, error)
	// ScheduleOCISecretDeletion schedules a secret for deletion at the RFC
	// 3339 time at, 1 to 30 days out. Empty means 30 days.
	ScheduleOCISecretDeletion(ctx context.Context, id, at, ifMatch string) (*OCISecretInfo, error)
	CancelOCISecretDeletion(ctx context.Context, id, ifMatch string) (*OCISecretInfo, error)
	ChangeSecretCompartment(ctx context.Context, id, compartmentID, ifMatch string) (etag string, err error)

	ListOCISecretVersions(ctx context.Context, secretID string) ([]OCISecretVersionInfo, error)
	GetOCISecretVersion(ctx context.Context, secretID string, number int64) (*OCISecretVersionInfo, error)
	ScheduleSecretVersionDeletion(ctx context.Context, secretID string, number int64, at, ifMatch string) (*OCISecretVersionInfo, error)
	CancelSecretVersionDeletion(ctx context.Context, secretID string, number int64, ifMatch string) (*OCISecretVersionInfo, error)

	// The secret-retrieval data plane, which reads secret values.
	GetSecretBundle(ctx context.Context, secretID string, sel OCIBundleSelector) (*OCISecretBundle, error)
	GetSecretBundleByName(ctx context.Context, vaultID, name string, sel OCIBundleSelector) (*OCISecretBundle, error)
	ListSecretBundleVersions(ctx context.Context, secretID string) ([]OCISecretVersionInfo, error)
}
