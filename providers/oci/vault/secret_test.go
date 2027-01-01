package vault

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

func TestCreateOCISecret(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	vaultID, keyID := newVaultAndKey(t, m, testCompartment)

	info, err := m.CreateOCISecret(ctx, &driver.OCISecretSpec{
		CompartmentID: testCompartment,
		VaultID:       vaultID,
		KeyID:         keyID,
		Name:          "db-password",
		Description:   "the database password",
		Content:       []byte("hunter2"),
		ContentName:   "v1",
		FreeformTags:  map[string]string{"env": "test"},
	})
	require.NoError(t, err)

	assert.True(t, strings.HasPrefix(info.ID, "ocid1.vaultsecret.oc1.iad."), "got %q", info.ID)
	assert.Equal(t, "db-password", info.Name)
	assert.Equal(t, StateActive, info.LifecycleState)
	assert.Equal(t, int64(1), info.CurrentVersionNumber)
	assert.Equal(t, testCompartment, info.CompartmentID)
	assert.Equal(t, "test", info.FreeformTags["env"])
}

func TestCreateOCISecretRejections(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	vaultID, keyID := newVaultAndKey(t, m, testCompartment)
	otherVault, otherKey := newVaultAndKey(t, m, otherCompart)

	base := &driver.OCISecretSpec{CompartmentID: testCompartment, VaultID: vaultID, KeyID: keyID, Name: "s", Content: []byte("v")}

	_, err := m.CreateOCISecret(ctx, base)
	require.NoError(t, err)

	withName := func(name string) *driver.OCISecretSpec {
		spec := *base
		spec.Name = name

		return &spec
	}

	specWithKey := func(name string, shape driver.OCIKeyShape) *driver.OCISecretSpec {
		t.Helper()

		key, err := m.CreateKey(ctx, &driver.OCIKeySpec{
			CompartmentID: testCompartment, VaultID: vaultID, DisplayName: name, Shape: shape,
		})
		require.NoError(t, err)

		spec := *base
		spec.Name = name
		spec.KeyID = key.ID

		return &spec
	}

	tests := []struct {
		name   string
		spec   *driver.OCISecretSpec
		expect cerrors.Code
	}{
		{name: "duplicate name", spec: base, expect: cerrors.AlreadyExists},
		{name: "space in name", spec: withName("my secret"), expect: cerrors.InvalidArgument},
		{name: "slash in name", spec: withName("my/secret"), expect: cerrors.InvalidArgument},
		{name: "non-ASCII letter in name", spec: withName("café"), expect: cerrors.InvalidArgument},
		{name: "all allowed character types", spec: withName("Db_pass-1.v2"), expect: cerrors.OK},
		{
			name:   "no name",
			spec:   &driver.OCISecretSpec{CompartmentID: testCompartment, VaultID: vaultID, KeyID: keyID, Content: []byte("v")},
			expect: cerrors.InvalidArgument,
		},
		{
			name:   "no vault",
			spec:   &driver.OCISecretSpec{CompartmentID: testCompartment, KeyID: keyID, Name: "x", Content: []byte("v")},
			expect: cerrors.InvalidArgument,
		},
		{
			name:   "no key",
			spec:   &driver.OCISecretSpec{CompartmentID: testCompartment, VaultID: vaultID, Name: "x", Content: []byte("v")},
			expect: cerrors.InvalidArgument,
		},
		{
			name: "unknown vault",
			spec: &driver.OCISecretSpec{CompartmentID: testCompartment, VaultID: "ocid1.vault.oc1.iad.x", KeyID: keyID, Name: "x",
				Content: []byte("v")},
			expect: cerrors.NotFound,
		},
		{
			name: "unknown key",
			spec: &driver.OCISecretSpec{CompartmentID: testCompartment, VaultID: vaultID, KeyID: "ocid1.key.oc1.iad.x", Name: "x",
				Content: []byte("v")},
			expect: cerrors.NotFound,
		},
		{
			name:   "key from another vault",
			spec:   &driver.OCISecretSpec{CompartmentID: testCompartment, VaultID: vaultID, KeyID: otherKey, Name: "x", Content: []byte("v")},
			expect: cerrors.InvalidArgument,
		},
		{name: "RSA key", spec: specWithKey("rsa", rsaShape), expect: cerrors.InvalidArgument},
		{name: "ECDSA key", spec: specWithKey("ecdsa", p256Shape), expect: cerrors.InvalidArgument},
		{
			name:   "AES-128 key",
			spec:   specWithKey("aes128", driver.OCIKeyShape{Algorithm: AlgorithmAES, Length: 16}),
			expect: cerrors.OK,
		},
		{
			name:   "AES-192 key",
			spec:   specWithKey("aes192", driver.OCIKeyShape{Algorithm: AlgorithmAES, Length: 24}),
			expect: cerrors.OK,
		},
		{name: "AES-256 key", spec: specWithKey("aes256", aesShape), expect: cerrors.OK},
		{
			name:   "vault from another compartment still resolves by OCID",
			spec:   &driver.OCISecretSpec{CompartmentID: otherCompart, VaultID: otherVault, KeyID: otherKey, Name: "x", Content: []byte("v")},
			expect: cerrors.OK,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := m.CreateOCISecret(ctx, tc.spec)
			if tc.expect == cerrors.OK {
				require.NoError(t, err)
				return
			}

			require.Error(t, err)
			assert.Equal(t, tc.expect, cerrors.GetCode(err))
		})
	}
}

func TestListOCISecretsFiltersByCompartmentVaultAndName(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	mine := newSecret(t, m, testCompartment, "mine", "a")
	newSecret(t, m, otherCompart, "theirs", "b")

	got, err := m.ListOCISecrets(ctx, testCompartment, "", "")
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "mine", got[0].Name)

	byVault, err := m.ListOCISecrets(ctx, testCompartment, mine.VaultID, "")
	require.NoError(t, err)
	assert.Len(t, byVault, 1)

	byName, err := m.ListOCISecrets(ctx, testCompartment, "", "mine")
	require.NoError(t, err)
	assert.Len(t, byName, 1)

	missing, err := m.ListOCISecrets(ctx, testCompartment, "", "nope")
	require.NoError(t, err)
	assert.Empty(t, missing)
}

func TestGetSecretBundleByNameLookups(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	s := newSecret(t, m, testCompartment, "named", "v")

	got, err := m.GetSecretBundleByName(ctx, s.VaultID, "named", driver.OCIBundleSelector{})
	require.NoError(t, err)
	assert.Equal(t, s.ID, got.SecretID)

	_, err = m.GetSecretBundleByName(ctx, s.VaultID, "other", driver.OCIBundleSelector{})
	assert.Equal(t, cerrors.NotFound, cerrors.GetCode(err))

	_, err = m.GetSecretBundleByName(ctx, "", "named", driver.OCIBundleSelector{})
	assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err))

	_, err = m.GetSecretBundleByName(ctx, s.VaultID, "", driver.OCIBundleSelector{})
	assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err))

	_, err = m.GetOCISecret(ctx, "ocid1.vaultsecret.oc1.iad.x")
	assert.Equal(t, cerrors.NotFound, cerrors.GetCode(err))
}

func TestSecretScheduledDeletionAndCancellation(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	s := newSecret(t, m, testCompartment, "doomed", "v")

	scheduled, err := m.ScheduleOCISecretDeletion(ctx, s.ID, "", "")
	require.NoError(t, err)
	assert.Equal(t, StatePendingDeletion, scheduled.LifecycleState)
	assert.Equal(t, "2026-01-31T00:00:00Z", scheduled.TimeOfDeletion)

	// Still addressable by OCID, and still listed by the OCI-shaped surface.
	listed, err := m.ListOCISecrets(ctx, testCompartment, "", "")
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Equal(t, StatePendingDeletion, listed[0].LifecycleState)

	_, err = m.ScheduleOCISecretDeletion(ctx, s.ID, "", "")
	assert.Equal(t, cerrors.FailedPrecondition, cerrors.GetCode(err))

	// A secret pending deletion cannot be updated.
	_, err = m.UpdateOCISecret(ctx, s.ID, &driver.OCISecretUpdate{})
	assert.Equal(t, cerrors.FailedPrecondition, cerrors.GetCode(err))

	restored, err := m.CancelOCISecretDeletion(ctx, s.ID, "")
	require.NoError(t, err)
	assert.Equal(t, StateActive, restored.LifecycleState)
	assert.Empty(t, restored.TimeOfDeletion)

	_, err = m.CancelOCISecretDeletion(ctx, s.ID, "")
	assert.Equal(t, cerrors.FailedPrecondition, cerrors.GetCode(err))
}

// A secret pending deletion keeps its name in its vault, as in real OCI, so
// recreating it is refused until the deletion is cancelled or completes.
func TestPendingSecretKeepsItsName(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	first := newSecret(t, m, testCompartment, "reused", "a")

	_, err := m.ScheduleOCISecretDeletion(ctx, first.ID, "", "")
	require.NoError(t, err)

	_, err = m.CreateOCISecret(ctx, &driver.OCISecretSpec{
		CompartmentID: testCompartment,
		VaultID:       first.VaultID,
		KeyID:         first.KeyID,
		Name:          "reused",
		Content:       []byte("b"),
	})
	require.Error(t, err)
	assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err))
	assert.Contains(t, err.Error(), "already exists")

	restored, err := m.CancelOCISecretDeletion(ctx, first.ID, "")
	require.NoError(t, err)
	assert.Equal(t, StateActive, restored.LifecycleState)
}

// A secret's key must be ENABLED to encrypt it, at create and at re-key.
func TestSecretsRequireAnEnabledKey(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	s := newSecret(t, m, testCompartment, "keyed", "a")

	other, err := m.CreateKey(ctx, &driver.OCIKeySpec{
		CompartmentID: testCompartment,
		VaultID:       s.VaultID,
		DisplayName:   "k2",
		Shape:         driver.OCIKeyShape{Algorithm: AlgorithmAES, Length: 32},
	})
	require.NoError(t, err)

	_, err = m.ScheduleKeyDeletion(ctx, other.ID, "", "")
	require.NoError(t, err)

	_, err = m.CreateOCISecret(ctx, &driver.OCISecretSpec{
		CompartmentID: testCompartment,
		VaultID:       s.VaultID,
		KeyID:         other.ID,
		Name:          "fresh",
		Content:       []byte("b"),
	})
	assert.Equal(t, cerrors.FailedPrecondition, cerrors.GetCode(err))
}

func TestUpdateOCISecret(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	s := newSecret(t, m, testCompartment, "updatable", "a")

	desc := "now described"

	got, err := m.UpdateOCISecret(ctx, s.ID, &driver.OCISecretUpdate{
		Description:  &desc,
		FreeformTags: map[string]string{"k": "v"},
	})
	require.NoError(t, err)
	assert.Equal(t, "now described", got.Description)
	assert.Equal(t, "v", got.FreeformTags["k"])
	assert.Equal(t, int64(1), got.CurrentVersionNumber)

	_, err = m.UpdateOCISecret(ctx, "ocid1.vaultsecret.oc1.iad.x", &driver.OCISecretUpdate{})
	assert.Equal(t, cerrors.NotFound, cerrors.GetCode(err))
}

func TestChangeSecretCompartment(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	s := newSecret(t, m, testCompartment, "movable", "a")

	_, err := m.ChangeSecretCompartment(ctx, s.ID, otherCompart, "")
	require.NoError(t, err)

	moved, err := m.GetOCISecret(ctx, s.ID)
	require.NoError(t, err)
	assert.Equal(t, otherCompart, moved.CompartmentID)

	left, err := m.ListOCISecrets(ctx, testCompartment, "", "")
	require.NoError(t, err)
	assert.Empty(t, left)

	assert.Equal(t, cerrors.InvalidArgument, errCode(m.ChangeSecretCompartment(ctx, s.ID, "", "")))
	assert.Equal(t, cerrors.NotFound,
		errCode(m.ChangeSecretCompartment(ctx, "ocid1.vaultsecret.oc1.iad.x", otherCompart, "")))
}

// OCI scopes secret names to the vault, so the same name in two vaults is two
// secrets rather than a conflict.
func TestSecretNamesAreUniquePerVault(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	vaultA, keyA := newVaultAndKey(t, m, testCompartment)
	vaultB, keyB := newVaultAndKey(t, m, testCompartment)

	first, err := m.CreateOCISecret(ctx, &driver.OCISecretSpec{
		CompartmentID: testCompartment,
		VaultID:       vaultA, KeyID: keyA,
		Name: "db-password", Content: []byte("a"),
	})
	require.NoError(t, err)

	second, err := m.CreateOCISecret(ctx, &driver.OCISecretSpec{
		CompartmentID: testCompartment,
		VaultID:       vaultB, KeyID: keyB,
		Name: "db-password", Content: []byte("b"),
	})
	require.NoError(t, err)

	assert.NotEqual(t, first.ID, second.ID)
	assert.Equal(t, vaultA, first.VaultID)
	assert.Equal(t, vaultB, second.VaultID)

	// Each vault's getByName resolves to its own secret.
	got, err := m.GetSecretBundleByName(ctx, vaultA, "db-password", driver.OCIBundleSelector{})
	require.NoError(t, err)
	assert.Equal(t, first.ID, got.SecretID)

	got, err = m.GetSecretBundleByName(ctx, vaultB, "db-password", driver.OCIBundleSelector{})
	require.NoError(t, err)
	assert.Equal(t, second.ID, got.SecretID)

	// Within one vault the name is still taken.
	_, err = m.CreateOCISecret(ctx, &driver.OCISecretSpec{
		CompartmentID: testCompartment,
		VaultID:       vaultA, KeyID: keyA,
		Name: "db-password", Content: []byte("c"),
	})
	assert.Equal(t, cerrors.AlreadyExists, cerrors.GetCode(err))
}

// An unrelated vault reusing the name must not block a restore.
func TestCancelDeletionAllowsTheSameNameInAnotherVault(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	first := newSecret(t, m, testCompartment, "shared", "a")
	vaultB, keyB := newVaultAndKey(t, m, testCompartment)

	_, err := m.ScheduleOCISecretDeletion(ctx, first.ID, "", "")
	require.NoError(t, err)

	_, err = m.CreateOCISecret(ctx, &driver.OCISecretSpec{
		CompartmentID: testCompartment,
		VaultID:       vaultB, KeyID: keyB,
		Name: "shared", Content: []byte("b"),
	})
	require.NoError(t, err)

	restored, err := m.CancelOCISecretDeletion(ctx, first.ID, "")
	require.NoError(t, err)
	assert.Equal(t, StateActive, restored.LifecycleState)
}

// A secret pending deletion is inaccessible at once: neither bundle read
// serves it until the deletion is cancelled.
func TestBundlesRefuseAPendingSecret(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	s := newSecret(t, m, testCompartment, "revoked", "a")

	_, err := m.ScheduleOCISecretDeletion(ctx, s.ID, "", "")
	require.NoError(t, err)

	_, err = m.GetSecretBundle(ctx, s.ID, driver.OCIBundleSelector{})
	assert.Equal(t, cerrors.NotFound, cerrors.GetCode(err))

	_, err = m.GetSecretBundleByName(ctx, s.VaultID, "revoked", driver.OCIBundleSelector{})
	assert.Equal(t, cerrors.NotFound, cerrors.GetCode(err))

	_, err = m.CancelOCISecretDeletion(ctx, s.ID, "")
	require.NoError(t, err)

	got, err := m.GetSecretBundleByName(ctx, s.VaultID, "revoked", driver.OCIBundleSelector{})
	require.NoError(t, err)
	assert.Equal(t, []byte("a"), got.Content)
}
