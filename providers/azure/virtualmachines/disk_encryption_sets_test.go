package virtualmachines

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/azure/keyvault"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	secretsdriver "github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

const desKeyBase = "https://kv1.vault.azure.net/keys/key1"

func newDESMock(t *testing.T) (m *Mock, kv *keyvault.Mock, version string) {
	t.Helper()

	m = newTestMock()
	kv = keyvault.New(m.opts)
	m.SetKeyVault(kv)

	key, err := kv.CreateKey(context.Background(), "kv1", "key1", &secretsdriver.KVCreateKeyParams{Kty: "RSA", KeySize: 2048})
	require.NoError(t, err)

	_, err = kv.CreateKey(context.Background(), "kv1", "ec1", &secretsdriver.KVCreateKeyParams{Kty: "EC", Curve: "P-256"})
	require.NoError(t, err)

	return m, kv, key.Version
}

func desWithKey(keyURL, vaultID string, rotate bool) driver.AzureDiskEncryptionSet {
	return driver.AzureDiskEncryptionSet{
		Name: "des", Subscription: "s1", ResourceGroup: "rg1", Location: "eastus",
		ActiveKey:                         driver.AzureDiskEncryptionKey{KeyURL: keyURL, SourceVaultID: vaultID},
		RotationToLatestKeyVersionEnabled: rotate,
	}
}

func TestDiskEncryptionSetKeyMustExist(t *testing.T) {
	ctx := context.Background()
	m, _, version := newDESMock(t)

	const vaults = "/subscriptions/s1/resourceGroups/rg1/providers/Microsoft.KeyVault/vaults/"

	for name, tc := range map[string]struct {
		keyURL, vaultID, want string
	}{
		"not a url":      {"not a url", "", "is not a valid Key Vault key URL"},
		"no version":     {desKeyBase, "", "must include the key version"},
		"other version":  {desKeyBase + "/deadbeef", "", "was not found"},
		"missing key":    {"https://kv1.vault.azure.net/keys/nokey/" + version, "", "was not found"},
		"other vault":    {desKeyBase + "/" + version, vaults + "other", "but sourceVault is 'other'"},
		"bad vault id":   {desKeyBase + "/" + version, "kv1", "is malformed"},
		"not an rsa key": {"https://kv1.vault.azure.net/keys/ec1", "", "needs an RSA key"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := m.PutDiskEncryptionSet(ctx, desWithKey(tc.keyURL, tc.vaultID, name == "not an rsa key"))
			require.True(t, cerrors.IsInvalidArgument(err), "error = %v", err)
			assert.Contains(t, cerrors.Message(err), tc.want)

			_, err = m.GetDiskEncryptionSet(ctx, "s1", "rg1", "des")
			require.True(t, cerrors.IsNotFound(err), "a refused set must not be stored")
		})
	}

	_, err := m.PutDiskEncryptionSet(ctx, desWithKey(desKeyBase+"/"+version, vaults+"KV1", false))
	require.NoError(t, err)

	// A bare-host key URL without a vault takes the vault from sourceVault.
	_, err = m.PutDiskEncryptionSet(ctx, desWithKey("https://127.0.0.1:4568/keys/key1/"+version, vaults+"kv1", false))
	require.NoError(t, err)
}

func TestDiskEncryptionSetRotatesKey(t *testing.T) {
	ctx := context.Background()
	m, kv, version := newDESMock(t)

	put, err := m.PutDiskEncryptionSet(ctx, desWithKey(desKeyBase, "", true))
	require.NoError(t, err)
	assert.Equal(t, desKeyBase+"/"+version, put.ActiveKey.KeyURL)

	pinned := desWithKey(desKeyBase+"/"+version, "", false)
	pinned.Name = "pinned"
	_, err = m.PutDiskEncryptionSet(ctx, pinned)
	require.NoError(t, err)

	rotated, err := kv.RotateKey(ctx, "kv1", "key1")
	require.NoError(t, err)
	require.NotEqual(t, version, rotated.Version)

	got, err := m.GetDiskEncryptionSet(ctx, "s1", "rg1", "des")
	require.NoError(t, err)
	assert.Equal(t, desKeyBase+"/"+rotated.Version, got.ActiveKey.KeyURL)

	list, err := m.ListDiskEncryptionSets(ctx, "s1", "")
	require.NoError(t, err)
	require.Len(t, list, 2)

	for _, des := range list {
		want := version
		if des.Name == "des" {
			want = rotated.Version
		}

		assert.Equal(t, desKeyBase+"/"+want, des.ActiveKey.KeyURL, des.Name)
	}
}
