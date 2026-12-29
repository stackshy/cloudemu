package virtualmachines

import (
	"context"
	"maps"
	"net/url"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	secretsdriver "github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

var _ driver.AzureDiskEncryptionSets = (*Mock)(nil)

// Disk encryption set encryption types real Azure accepts.
const (
	desTypeAtRestCustomer             = "EncryptionAtRestWithCustomerKey"
	desTypeAtRestPlatformAndCustomer  = "EncryptionAtRestWithPlatformAndCustomerKeys"
	desTypeConfidentialVMCustomerKeys = "ConfidentialVmEncryptedWithCustomerKey"
)

// Parts of a Key Vault key URL.
const (
	managedHSMHostSuffix = ".managedhsm."
	keysPathSegment      = "keys"
	ktyRSAPrefix         = "RSA"
	minKeySegments       = 2 // keys/{name}
	maxKeySegments       = 3 // keys/{name}/{version}
)

// KeyVault is the part of Key Vault a disk encryption set reads: whether its
// vault is live, and its key.
type KeyVault interface {
	GetKey(ctx context.Context, vault, name, version string) (*secretsdriver.KVKey, error)
	IsVaultSoftDeleted(name string) bool
}

// SetKeyVault wires the key vault in. Without it a disk encryption set's key
// URL is checked for its shape only and is reported as it was stored.
func (m *Mock) SetKeyVault(kv KeyVault) {
	m.keyVault = kv
}

func cloneDES(in *driver.AzureDiskEncryptionSet) driver.AzureDiskEncryptionSet {
	out := *in
	out.Tags = maps.Clone(in.Tags)

	if in.Identity != nil {
		id := *in.Identity
		id.UserAssigned = maps.Clone(in.Identity.UserAssigned)
		out.Identity = &id
	}

	return out
}

// PutDiskEncryptionSet creates or replaces a disk encryption set. An empty
// encryption type defaults to EncryptionAtRestWithCustomerKey. A system-assigned
// identity gets a stable principal and tenant id, minted from the set's
// identity so it is the same across reads and updates. The active key must
// exist in its vault.
//
//nolint:gocritic // des mirrors the interface's by-value request payload.
func (m *Mock) PutDiskEncryptionSet(
	ctx context.Context, des driver.AzureDiskEncryptionSet,
) (*driver.AzureDiskEncryptionSet, error) {
	if err := requireLocation(des.Location); err != nil {
		return nil, err
	}

	if des.ActiveKey.KeyURL == "" && !m.diskEncryptionSets.Has(scopedKey(des.Subscription, des.ResourceGroup, des.Name)) {
		return nil, cerrors.New(cerrors.InvalidArgument,
			"The property 'properties.activeKey.keyUrl' is required for a disk encryption set.")
	}

	if err := m.checkActiveKey(ctx, &des); err != nil {
		return nil, err
	}

	if des.EncryptionType == "" {
		des.EncryptionType = desTypeAtRestCustomer
	}

	switch des.EncryptionType {
	case desTypeAtRestCustomer, desTypeAtRestPlatformAndCustomer, desTypeConfidentialVMCustomerKeys:
	default:
		return nil, cerrors.Newf(cerrors.InvalidArgument, "encryptionType %q is invalid", des.EncryptionType)
	}

	des.Identity = resolveIdentity(des.Identity, "des/"+scopedKey(des.Subscription, des.ResourceGroup, des.Name))

	stored := cloneDES(&des)
	m.diskEncryptionSets.Set(scopedKey(des.Subscription, des.ResourceGroup, des.Name), &stored)

	out := m.reportDES(ctx, &stored)

	return &out, nil
}

// GetDiskEncryptionSet returns one disk encryption set. A set that follows the
// latest key version reports the key's current version, as every read does.
func (m *Mock) GetDiskEncryptionSet(
	ctx context.Context, subscription, resourceGroup, name string,
) (*driver.AzureDiskEncryptionSet, error) {
	des, ok := m.diskEncryptionSets.Get(scopedKey(subscription, resourceGroup, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "disk encryption set %q not found", name)
	}

	out := m.reportDES(ctx, des)

	return &out, nil
}

// ListDiskEncryptionSets lists the sets of a subscription, optionally narrowed
// to one resource group.
func (m *Mock) ListDiskEncryptionSets(
	ctx context.Context, subscription, resourceGroup string,
) ([]driver.AzureDiskEncryptionSet, error) {
	return sortedClones(m.diskEncryptionSets.All(), m.desReporter(ctx), func(d *driver.AzureDiskEncryptionSet) bool {
		return inScope(d.Subscription, d.ResourceGroup, subscription, resourceGroup)
	}), nil
}

// DeleteDiskEncryptionSet removes a disk encryption set.
func (m *Mock) DeleteDiskEncryptionSet(ctx context.Context, subscription, resourceGroup, name string) (err error) {
	defer m.Extensions().Deleted(ctx, &err, subscription, resourceGroup, "Microsoft.Compute/diskEncryptionSets", name)

	if !m.diskEncryptionSets.Delete(scopedKey(subscription, resourceGroup, name)) {
		return cerrors.Newf(cerrors.NotFound, "disk encryption set %q not found", name)
	}

	return nil
}

// AllDiskEncryptionSets lists every set across subscriptions, for the
// cross-service inventory.
func (m *Mock) AllDiskEncryptionSets(ctx context.Context) ([]driver.AzureDiskEncryptionSet, error) {
	return sortedClones(m.diskEncryptionSets.All(), m.desReporter(ctx), nil), nil
}

// reportDES is the copy of a stored set a caller gets: when the set follows the
// latest key version, its active key is the key's current version.
func (m *Mock) reportDES(ctx context.Context, des *driver.AzureDiskEncryptionSet) driver.AzureDiskEncryptionSet {
	out := cloneDES(des)

	if out.RotationToLatestKeyVersionEnabled {
		if latest := m.latestKeyURL(ctx, out.ActiveKey.KeyURL); latest != "" {
			out.ActiveKey.KeyURL = latest
		}
	}

	return out
}

func (m *Mock) desReporter(ctx context.Context) func(*driver.AzureDiskEncryptionSet) driver.AzureDiskEncryptionSet {
	return func(des *driver.AzureDiskEncryptionSet) driver.AzureDiskEncryptionSet { return m.reportDES(ctx, des) }
}

// keyRef is a Key Vault key URL split into vault, key name and version.
type keyRef struct {
	vault   string
	name    string
	version string
}

// parseKeyURL splits a Key Vault key URL into vault, key name and version. Two
// forms are accepted, matching how the Key Vault data plane is addressed: the
// vault host https://{vault}.vault.azure.net/keys/{name}[/{version}], and the
// bare host of a local server, https://host:port/{vault}/keys/{name}[/{version}].
// A bare-host URL without a vault segment (the id a local server reports for a
// key) parses with an empty vault. ok is false for a URL that is none of these.
func parseKeyURL(raw string) (keyRef, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return keyRef{}, false
	}

	segs := strings.Split(strings.Trim(u.Path, "/"), "/")
	vault := ""

	if i := strings.Index(strings.ToLower(u.Hostname()), ".vault."); i > 0 {
		vault = u.Hostname()[:i]
	} else if !strings.EqualFold(segs[0], keysPathSegment) {
		vault, segs = segs[0], segs[1:]
	}

	if len(segs) < minKeySegments || len(segs) > maxKeySegments || !strings.EqualFold(segs[0], keysPathSegment) || segs[1] == "" {
		return keyRef{}, false
	}

	ref := keyRef{vault: strings.ToLower(vault), name: segs[1]}
	if len(segs) == maxKeySegments {
		ref.version = segs[2]
	}

	return ref, true
}

// latestKeyURL returns rawURL pointing at the key's current version, or "" when
// it cannot be resolved.
func (m *Mock) latestKeyURL(ctx context.Context, rawURL string) string {
	ref, ok := parseKeyURL(rawURL)
	if !ok || m.keyVault == nil || ref.vault == "" {
		return ""
	}

	key, err := m.keyVault.GetKey(ctx, ref.vault, ref.name, "")
	if err != nil {
		return ""
	}

	if ref.version != "" {
		return strings.TrimSuffix(rawURL, ref.version) + key.Version
	}

	return strings.TrimSuffix(rawURL, "/") + "/" + key.Version
}

// checkActiveKey validates a set's active key: the URL must be a key URL, the
// key must exist and be an RSA key, the source vault must be the vault the URL
// names, and the URL must carry a version unless the set follows the latest key
// version. A managed HSM key is not looked up.
func (m *Mock) checkActiveKey(ctx context.Context, des *driver.AzureDiskEncryptionSet) error {
	keyURL := des.ActiveKey.KeyURL
	if keyURL == "" {
		return nil
	}

	ref, ok := parseKeyURL(keyURL)
	if !ok {
		return cerrors.Newf(cerrors.InvalidArgument, "The key URL '%s' is not a valid Key Vault key URL.", keyURL)
	}

	if ref.version == "" && !des.RotationToLatestKeyVersionEnabled {
		return cerrors.Newf(cerrors.InvalidArgument,
			"The key URL '%s' must include the key version unless rotationToLatestKeyVersionEnabled is true.", keyURL)
	}

	if err := vaultMismatch(des.ActiveKey.SourceVaultID, &ref); err != nil {
		return err
	}

	if m.keyVault == nil || ref.vault == "" || strings.Contains(strings.ToLower(keyURL), managedHSMHostSuffix) {
		return nil
	}

	return m.checkKeyExists(ctx, &ref, keyURL)
}

// checkKeyExists looks the key up: its vault must be live, the key (at its
// version) must exist, and it must be an RSA key.
func (m *Mock) checkKeyExists(ctx context.Context, ref *keyRef, keyURL string) error {
	if m.keyVault.IsVaultSoftDeleted(ref.vault) {
		return cerrors.Newf(cerrors.InvalidArgument, "The Key Vault '%s' was not found.", ref.vault)
	}

	key, err := m.keyVault.GetKey(ctx, ref.vault, ref.name, ref.version)
	if err != nil {
		return cerrors.Newf(cerrors.InvalidArgument, "The Key Vault key '%s' was not found.", keyURL)
	}

	if !strings.HasPrefix(strings.ToUpper(key.Kty), ktyRSAPrefix) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"The Key Vault key '%s' is a %s key; a disk encryption set needs an RSA key.", ref.name, key.Kty)
	}

	return nil
}

// vaultMismatch rejects a source vault that is not the vault the key URL names.
// A key URL that names no vault takes the source vault's name.
func vaultMismatch(sourceVaultID string, ref *keyRef) error {
	if sourceVaultID == "" {
		return nil
	}

	vault, ok := netdriver.ParseAzureResourceID(sourceVaultID)
	if !ok {
		return cerrors.Newf(cerrors.InvalidArgument, "The source vault id '%s' is malformed.", sourceVaultID)
	}

	if ref.vault == "" {
		ref.vault = vault.Name
	}

	if !strings.EqualFold(vault.Name, ref.vault) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"The key URL names vault '%s' but sourceVault is '%s'.", ref.vault, vault.Name)
	}

	return nil
}
