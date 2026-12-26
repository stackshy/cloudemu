package vault

import (
	"context"

	vaultprovider "github.com/stackshy/cloudemu/v2/providers/oci/vault"
)

// VaultManagement is the KMS vault surface. The portable secrets driver has no
// container above a secret at all, so every vault operation lives here.
//
//nolint:revive // Management alone would not distinguish it from the key and secret surfaces.
type VaultManagement interface {
	CreateVault(ctx context.Context, spec *vaultprovider.VaultSpec) (*vaultprovider.VaultInfo, error)
	GetVault(id string) (*vaultprovider.VaultInfo, error)
	ListVaults(compartmentID string) ([]vaultprovider.VaultInfo, error)
	UpdateVault(ctx context.Context, id string, upd vaultprovider.Update) (*vaultprovider.VaultInfo, error)
	ScheduleVaultDeletion(ctx context.Context, id, at, ifMatch string) (*vaultprovider.VaultInfo, error)
	CancelVaultDeletion(ctx context.Context, id, ifMatch string) (*vaultprovider.VaultInfo, error)
	ChangeVaultCompartment(ctx context.Context, id, compartmentID, ifMatch string) (etag string, err error)
	VaultIDByLabel(label string) (string, bool)
}

// KeyManagement is the master encryption key surface. OCI Vault carries key
// management alongside secret storage; no other cloud in this repo puts the
// two behind one service, so the portable driver models neither keys nor the
// rotation that minting a key version performs.
type KeyManagement interface {
	CreateKey(ctx context.Context, spec *vaultprovider.KeySpec) (*vaultprovider.KeyInfo, error)
	GetKey(id string) (*vaultprovider.KeyInfo, error)
	ListKeys(compartmentID, vaultID string) ([]vaultprovider.KeyInfo, error)
	UpdateKey(ctx context.Context, id string, upd vaultprovider.Update) (*vaultprovider.KeyInfo, error)
	EnableKey(ctx context.Context, id, ifMatch string) (*vaultprovider.KeyInfo, error)
	DisableKey(ctx context.Context, id, ifMatch string) (*vaultprovider.KeyInfo, error)
	ScheduleKeyDeletion(ctx context.Context, id, at, ifMatch string) (*vaultprovider.KeyInfo, error)
	CancelKeyDeletion(ctx context.Context, id, ifMatch string) (*vaultprovider.KeyInfo, error)
	ChangeKeyCompartment(ctx context.Context, id, compartmentID, ifMatch string) (etag string, err error)

	CreateKeyVersion(ctx context.Context, keyID string) (*vaultprovider.KeyVersionInfo, error)
	GetKeyVersion(keyID, versionID string) (*vaultprovider.KeyVersionInfo, error)
	ListKeyVersions(keyID string) ([]vaultprovider.KeyVersionInfo, error)
	ScheduleKeyVersionDeletion(ctx context.Context, keyID, versionID, at, ifMatch string) (*vaultprovider.KeyVersionInfo, error)
	CancelKeyVersionDeletion(ctx context.Context, keyID, versionID, ifMatch string) (*vaultprovider.KeyVersionInfo, error)
}

// KeyCrypto is the KMS crypto endpoint. The portable KMS driver addresses keys
// and versions its own way, so it does not fit here either.
type KeyCrypto interface {
	Encrypt(in *vaultprovider.EncryptInput) (*vaultprovider.EncryptedData, error)
	Decrypt(in *vaultprovider.DecryptInput) (*vaultprovider.DecryptedData, error)
	GenerateDataKey(in *vaultprovider.DataKeyInput) (*vaultprovider.DataKey, error)
	Sign(in *vaultprovider.SignInput) (*vaultprovider.SignedData, error)
	Verify(in *vaultprovider.SignInput, signature []byte) (bool, error)
}

// SecretManagement is the OCI-shaped secret surface. The portable driver keys
// secrets by name, lists them unscoped, deletes them outright and gives a
// version nothing but an identifier; OCI addresses secrets by OCID, scopes
// them to a compartment and a vault, only ever schedules a deletion, and
// stages each version CURRENT, PENDING, PREVIOUS or DEPRECATED.
type SecretManagement interface {
	CreateOCISecret(ctx context.Context, spec *vaultprovider.SecretSpec) (*vaultprovider.SecretInfo, error)
	GetOCISecret(id string) (*vaultprovider.SecretInfo, error)
	ListOCISecrets(compartmentID, vaultID, name string) ([]vaultprovider.SecretInfo, error)
	UpdateOCISecret(ctx context.Context, id string, upd *vaultprovider.SecretUpdate) (*vaultprovider.SecretInfo, error)
	ScheduleOCISecretDeletion(ctx context.Context, id, at, ifMatch string) (*vaultprovider.SecretInfo, error)
	CancelOCISecretDeletion(ctx context.Context, id, ifMatch string) (*vaultprovider.SecretInfo, error)
	ChangeSecretCompartment(ctx context.Context, id, compartmentID, ifMatch string) (etag string, err error)

	ListOCISecretVersions(secretID string) ([]vaultprovider.SecretVersionInfo, error)
	GetOCISecretVersion(secretID string, number int64) (*vaultprovider.SecretVersionInfo, error)
	ScheduleSecretVersionDeletion(
		ctx context.Context, secretID string, number int64, at, ifMatch string,
	) (*vaultprovider.SecretVersionInfo, error)
	CancelSecretVersionDeletion(ctx context.Context, secretID string, number int64, ifMatch string) (*vaultprovider.SecretVersionInfo, error)

	GetSecretBundle(secretID string, sel vaultprovider.BundleSelector) (*vaultprovider.SecretBundle, error)
	GetSecretBundleByName(vaultID, name string, sel vaultprovider.BundleSelector) (*vaultprovider.SecretBundle, error)
	ListSecretBundleVersions(secretID string) ([]vaultprovider.SecretVersionInfo, error)
}

// Extras is everything OCI Vault does that the portable secrets driver's seven
// operations cannot express. *providers/oci/vault.Mock satisfies it; any
// driver that does not is served 501 for every path this handler claims.
type Extras interface {
	VaultManagement
	KeyManagement
	KeyCrypto
	SecretManagement
}
