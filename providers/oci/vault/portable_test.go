package vault

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

func TestPortableCreateSecretMintsTheDefaultVault(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	info, err := m.CreateSecret(ctx, driver.SecretConfig{
		Name:        "api-key",
		Description: "the api key",
		Tags:        map[string]string{"env": "dev"},
	}, []byte("s3cret"))
	require.NoError(t, err)

	assert.True(t, strings.HasPrefix(info.ID, "ocid1.vaultsecret.oc1.iad."), "got %q", info.ID)
	assert.Equal(t, info.ID, info.ResourceID)
	assert.Equal(t, "api-key", info.Name)
	assert.Equal(t, "the api key", info.Description)
	assert.Equal(t, "dev", info.Tags["env"])
	assert.NotEmpty(t, info.CreatedAt)
	assert.NotEmpty(t, info.UpdatedAt)

	// The vault and key OCI requires were created on demand.
	vaults, err := m.ListVaults(ctx, testCompartment)
	require.NoError(t, err)
	require.Len(t, vaults, 1)
	assert.Equal(t, defaultVaultName, vaults[0].DisplayName)

	keys, err := m.ListKeys(ctx, testCompartment, vaults[0].ID)
	require.NoError(t, err)
	require.Len(t, keys, 1)
	assert.Equal(t, defaultKeyName, keys[0].DisplayName)

	// A second secret reuses them rather than minting another vault.
	_, err = m.CreateSecret(ctx, driver.SecretConfig{Name: "second"}, []byte("v"))
	require.NoError(t, err)

	vaults, err = m.ListVaults(ctx, testCompartment)
	require.NoError(t, err)
	assert.Len(t, vaults, 1)
}

func TestPortableCreateSecretErrors(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, err := m.CreateSecret(ctx, driver.SecretConfig{}, []byte("v"))
	assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err))

	_, err = m.CreateSecret(ctx, driver.SecretConfig{Name: "dup"}, []byte("a"))
	require.NoError(t, err)

	_, err = m.CreateSecret(ctx, driver.SecretConfig{Name: "dup"}, []byte("b"))
	assert.Equal(t, cerrors.AlreadyExists, cerrors.GetCode(err))
}

func TestPortableGetAndListSecrets(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	for _, name := range []string{"a", "b"} {
		_, err := m.CreateSecret(ctx, driver.SecretConfig{Name: name}, []byte(name))
		require.NoError(t, err)
	}

	got, err := m.GetSecret(ctx, "a")
	require.NoError(t, err)
	assert.Equal(t, "a", got.Name)

	_, err = m.GetSecret(ctx, "missing")
	assert.Equal(t, cerrors.NotFound, cerrors.GetCode(err))

	list, err := m.ListSecrets(ctx)
	require.NoError(t, err)
	assert.Len(t, list, 2)
}

// The portable delete maps onto OCI's scheduled deletion: the secret moves to
// PENDING_DELETION at the soonest OCI permits and the portable operations then
// treat it as gone, while the OCI-shaped surface can still bring it back.
func TestPortableDeleteSchedulesDeletion(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	created, err := m.CreateSecret(ctx, driver.SecretConfig{Name: "soft"}, []byte("v"))
	require.NoError(t, err)

	require.NoError(t, m.DeleteSecret(ctx, "soft"))

	oci, err := m.GetOCISecret(ctx, created.ID)
	require.NoError(t, err)
	assert.Equal(t, StatePendingDeletion, oci.LifecycleState)
	assert.Equal(t, "2026-01-02T00:00:00Z", oci.TimeOfDeletion)

	// Gone as far as every portable operation is concerned.
	_, err = m.GetSecret(ctx, "soft")
	assert.Equal(t, cerrors.NotFound, cerrors.GetCode(err))

	list, err := m.ListSecrets(ctx)
	require.NoError(t, err)
	assert.Empty(t, list)

	_, err = m.PutSecretValue(ctx, "soft", []byte("v2"))
	assert.Equal(t, cerrors.NotFound, cerrors.GetCode(err))

	_, err = m.GetSecretValue(ctx, "soft", "")
	assert.Equal(t, cerrors.NotFound, cerrors.GetCode(err))

	_, err = m.ListSecretVersions(ctx, "soft")
	assert.Equal(t, cerrors.NotFound, cerrors.GetCode(err))

	assert.Equal(t, cerrors.NotFound, cerrors.GetCode(m.DeleteSecret(ctx, "soft")))

	// Cancelling the OCI-side deletion brings it back to the portable view.
	_, err = m.CancelOCISecretDeletion(ctx, created.ID, "")
	require.NoError(t, err)

	back, err := m.GetSecret(ctx, "soft")
	require.NoError(t, err)
	assert.Equal(t, created.ID, back.ID)
}

// A deleted name stays taken while the deletion is pending, as on the AWS
// Secrets Manager mock.
func TestPortableDeleteKeepsTheNameReserved(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, err := m.CreateSecret(ctx, driver.SecretConfig{Name: "soft"}, []byte("v"))
	require.NoError(t, err)

	require.NoError(t, m.DeleteSecret(ctx, "soft"))

	_, err = m.CreateSecret(ctx, driver.SecretConfig{Name: "soft"}, []byte("again"))
	assert.Equal(t, cerrors.FailedPrecondition, cerrors.GetCode(err))
}

// Once the default vault is scheduled for deletion, the next portable create
// mints a fresh default rather than failing for good.
func TestPortableCreateReplacesAPendingDefaultVault(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	first, err := m.CreateSecret(ctx, driver.SecretConfig{Name: "a"}, []byte("v"))
	require.NoError(t, err)

	old, err := m.GetOCISecret(ctx, first.ID)
	require.NoError(t, err)

	_, err = m.ScheduleVaultDeletion(ctx, old.VaultID, "", "")
	require.NoError(t, err)

	second, err := m.CreateSecret(ctx, driver.SecretConfig{Name: "b"}, []byte("v"))
	require.NoError(t, err)

	fresh, err := m.GetOCISecret(ctx, second.ID)
	require.NoError(t, err)
	assert.NotEqual(t, old.VaultID, fresh.VaultID)
	assert.Equal(t, fresh.VaultID, m.defaultVaultID)
}

func TestPortableSecretValues(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, err := m.CreateSecret(ctx, driver.SecretConfig{Name: "rotated"}, []byte("one"))
	require.NoError(t, err)

	second, err := m.PutSecretValue(ctx, "rotated", []byte("two"))
	require.NoError(t, err)
	assert.Equal(t, "2", second.VersionID)
	assert.True(t, second.Current)

	current, err := m.GetSecretValue(ctx, "rotated", "")
	require.NoError(t, err)
	assert.Equal(t, []byte("two"), current.Value)

	first, err := m.GetSecretValue(ctx, "rotated", "1")
	require.NoError(t, err)
	assert.Equal(t, []byte("one"), first.Value)
	assert.False(t, first.Current)

	versions, err := m.ListSecretVersions(ctx, "rotated")
	require.NoError(t, err)
	require.Len(t, versions, 2)
	assert.Equal(t, "1", versions[0].VersionID)

	_, err = m.GetSecretValue(ctx, "rotated", "9")
	assert.Equal(t, cerrors.NotFound, cerrors.GetCode(err))

	// OCI numbers versions, so a non-numeric identifier cannot name one.
	_, err = m.GetSecretValue(ctx, "rotated", "AWSCURRENT")
	assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err))
}

// The portable write goes through the same stage ladder as an OCI update.
func TestPortablePutSecretValueStagesLikeOCI(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	created, err := m.CreateSecret(ctx, driver.SecretConfig{Name: "staged"}, []byte("one"))
	require.NoError(t, err)

	_, err = m.PutSecretValue(ctx, "staged", []byte("two"))
	require.NoError(t, err)

	assert.Equal(t, map[int64][]string{
		1: {StagePrevious},
		2: {StageCurrent, StageLatest},
	}, stagesOf(t, m, created.ID))
}

// A secret created through the OCI-shaped surface, in a vault the portable
// driver never made, is still addressable by the portable operations.
func TestPortableReadsReachAnotherVault(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	vaultID, keyID := newVaultAndKey(t, m, testCompartment)

	native, err := m.CreateOCISecret(ctx, &driver.OCISecretSpec{
		CompartmentID: testCompartment,
		VaultID:       vaultID, KeyID: keyID,
		Name: "elsewhere", Content: []byte("native"),
	})
	require.NoError(t, err)

	got, err := m.GetSecret(ctx, "elsewhere")
	require.NoError(t, err)
	assert.Equal(t, native.ID, got.ID)

	v, err := m.GetSecretValue(ctx, "elsewhere", "")
	require.NoError(t, err)
	assert.Equal(t, []byte("native"), v.Value)

	versions, err := m.ListSecretVersions(ctx, "elsewhere")
	require.NoError(t, err)
	assert.Len(t, versions, 1)

	list, err := m.ListSecrets(ctx)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, native.ID, list[0].ID)

	// And it is writable through the portable surface.
	_, err = m.PutSecretValue(ctx, "elsewhere", []byte("v2"))
	require.NoError(t, err)
}

// OCI scopes secret names to the vault, so one bare name can reach two
// secrets. Every portable operation that keys by name rejects that rather than
// silently picking one, and names both vaults so the caller can tell them apart.
func TestPortableRejectsAnAmbiguousName(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	vaultA, keyA := newVaultAndKey(t, m, testCompartment)
	vaultB, keyB := newVaultAndKey(t, m, testCompartment)

	for _, v := range []struct{ vaultID, keyID, value string }{
		{vaultA, keyA, "a"}, {vaultB, keyB, "b"},
	} {
		_, err := m.CreateOCISecret(ctx, &driver.OCISecretSpec{
			CompartmentID: testCompartment,
			VaultID:       v.vaultID, KeyID: v.keyID,
			Name: "shared", Content: []byte(v.value),
		})
		require.NoError(t, err)
	}

	_, err := m.GetSecret(ctx, "shared")
	require.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err))
	assert.Contains(t, err.Error(), vaultA)
	assert.Contains(t, err.Error(), vaultB)

	_, err = m.GetSecretValue(ctx, "shared", "")
	assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err))

	_, err = m.PutSecretValue(ctx, "shared", []byte("v"))
	assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err))

	_, err = m.ListSecretVersions(ctx, "shared")
	assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err))

	assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(m.DeleteSecret(ctx, "shared")))

	// Listing still reports both: it needs no name to address them.
	list, err := m.ListSecrets(ctx)
	require.NoError(t, err)
	assert.Len(t, list, 2)

	// Scheduling one for deletion releases its name, so the other resolves.
	byName, err := m.GetSecretBundleByName(ctx, vaultA, "shared", driver.OCIBundleSelector{})
	require.NoError(t, err)
	_, err = m.ScheduleOCISecretDeletion(ctx, byName.SecretID, "", "")
	require.NoError(t, err)

	got, err := m.GetSecret(ctx, "shared")
	require.NoError(t, err)
	assert.NotEqual(t, byName.SecretID, got.ID)
}

// The portable create refuses a name another vault already holds, rather than
// minting a secret its own reads would then call ambiguous.
func TestPortableCreateRefusesANameAnotherVaultHolds(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	vaultID, keyID := newVaultAndKey(t, m, testCompartment)

	_, err := m.CreateOCISecret(ctx, &driver.OCISecretSpec{
		CompartmentID: testCompartment,
		VaultID:       vaultID, KeyID: keyID,
		Name: "taken", Content: []byte("native"),
	})
	require.NoError(t, err)

	_, err = m.CreateSecret(ctx, driver.SecretConfig{Name: "taken"}, []byte("portable"))
	require.Equal(t, cerrors.AlreadyExists, cerrors.GetCode(err))
	assert.Contains(t, err.Error(), vaultID)

	// A free name is unaffected.
	_, err = m.CreateSecret(ctx, driver.SecretConfig{Name: "free"}, []byte("portable"))
	require.NoError(t, err)
}
