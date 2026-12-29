package driver

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// OCIKeyShape is the algorithm and size of an OCI master encryption key.
type OCIKeyShape struct {
	Algorithm string
	Length    int
	// CurveID names the curve an ECDSA key uses; empty for AES and RSA.
	CurveID string
}

// OCIKeySpec describes a master encryption key to create.
type OCIKeySpec struct {
	CompartmentID string
	// VaultID may be empty while the tenancy has exactly one vault.
	VaultID     string
	DisplayName string
	Shape       OCIKeyShape
	// ProtectionMode is HSM or SOFTWARE; empty means HSM, OCI's default.
	ProtectionMode string
	FreeformTags   map[string]string
	// Unsupported names the fields of the request that CloudEmu does not model.
	// A request with one is refused.
	Unsupported []string
}

// OCIKeyInfo describes a master encryption key.
type OCIKeyInfo struct {
	ID                string
	CompartmentID     string
	VaultID           string
	DisplayName       string
	Shape             OCIKeyShape
	ProtectionMode    string
	LifecycleState    string
	CurrentKeyVersion string
	TimeCreated       string
	TimeOfDeletion    string
	Etag              string
	FreeformTags      map[string]string
}

// OCIKeyVersionInfo describes one version of a master encryption key. Rotating
// a key is creating a new version of it.
type OCIKeyVersionInfo struct {
	ID             string
	KeyID          string
	VaultID        string
	CompartmentID  string
	LifecycleState string
	TimeCreated    string
	TimeOfDeletion string
	Etag           string
}

// OCIKeys is an optional capability: the master encryption keys of an OCI
// vault and their versions. OCI Vault carries key management alongside secret
// storage, addresses keys by OCID and scopes them to a compartment and a vault,
// so the KMS driver does not fit. providers/oci/vault implements it.
type OCIKeys interface {
	CreateKey(ctx context.Context, spec *OCIKeySpec) (*OCIKeyInfo, error)
	GetKey(ctx context.Context, id string) (*OCIKeyInfo, error)
	ListKeys(ctx context.Context, compartmentID, vaultID string) ([]OCIKeyInfo, error)
	UpdateKey(ctx context.Context, id string, upd OCIVaultUpdate) (*OCIKeyInfo, error)
	EnableKey(ctx context.Context, id, ifMatch string) (*OCIKeyInfo, error)
	DisableKey(ctx context.Context, id, ifMatch string) (*OCIKeyInfo, error)
	// ScheduleKeyDeletion schedules a key for deletion at the RFC 3339 time
	// at, 7 to 30 days out. Empty means 30 days.
	ScheduleKeyDeletion(ctx context.Context, id, at, ifMatch string) (*OCIKeyInfo, error)
	CancelKeyDeletion(ctx context.Context, id, ifMatch string) (*OCIKeyInfo, error)
	ChangeKeyCompartment(ctx context.Context, id, compartmentID, ifMatch string) (etag string, err error)
	// KeyVaultID returns the vault that holds a key. The wire layer uses it to
	// check that a request came in on that vault's own host.
	KeyVaultID(ctx context.Context, id string) (vaultID string, found bool)

	// CreateKeyVersion rotates a key: the new version becomes its current one.
	CreateKeyVersion(ctx context.Context, keyID string) (*OCIKeyVersionInfo, error)
	GetKeyVersion(ctx context.Context, keyID, versionID string) (*OCIKeyVersionInfo, error)
	ListKeyVersions(ctx context.Context, keyID string) ([]OCIKeyVersionInfo, error)
	ScheduleKeyVersionDeletion(ctx context.Context, keyID, versionID, at, ifMatch string) (*OCIKeyVersionInfo, error)
	CancelKeyVersionDeletion(ctx context.Context, keyID, versionID, ifMatch string) (*OCIKeyVersionInfo, error)
}

// CheckOCIKeyVault refuses a key of keyVault on the crypto endpoint of
// endpointVault, which is empty for an endpoint that belongs to no vault.
func CheckOCIKeyVault(keyID, keyVault, endpointVault string) error {
	if endpointVault == "" || endpointVault != keyVault {
		return cerrors.Newf(cerrors.NotFound, "key %s not found in the vault this endpoint serves", keyID)
	}

	return nil
}
