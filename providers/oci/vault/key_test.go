package vault

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

func TestCreateKey(t *testing.T) {
	ctx := t.Context()
	tests := []struct {
		name       string
		shape      driver.OCIKeyShape
		mode       string
		expectErr  cerrors.Code
		expectMode string
	}{
		{
			name:       "AES key defaults to HSM",
			shape:      driver.OCIKeyShape{Algorithm: AlgorithmAES, Length: 32},
			expectMode: ProtectionModeHSM,
		},
		{
			name:       "software RSA key",
			shape:      driver.OCIKeyShape{Algorithm: AlgorithmRSA, Length: 256},
			mode:       ProtectionModeSoftware,
			expectMode: ProtectionModeSoftware,
		},
		{
			name:       "ECDSA key with a curve",
			shape:      driver.OCIKeyShape{Algorithm: AlgorithmECDSA, Length: 32, CurveID: "NIST_P256"},
			expectMode: ProtectionModeHSM,
		},
		{
			name:      "unknown algorithm",
			shape:     driver.OCIKeyShape{Algorithm: "TWOFISH", Length: 32},
			expectErr: cerrors.InvalidArgument,
		},
		{
			name:      "bad length for the algorithm",
			shape:     driver.OCIKeyShape{Algorithm: AlgorithmAES, Length: 17},
			expectErr: cerrors.InvalidArgument,
		},
		{
			name:      "ECDSA without a curve",
			shape:     driver.OCIKeyShape{Algorithm: AlgorithmECDSA, Length: 32},
			expectErr: cerrors.InvalidArgument,
		},
		{
			name:      "curve on a non-ECDSA key",
			shape:     driver.OCIKeyShape{Algorithm: AlgorithmAES, Length: 32, CurveID: "NIST_P256"},
			expectErr: cerrors.InvalidArgument,
		},
		{
			name:      "unknown protection mode",
			shape:     driver.OCIKeyShape{Algorithm: AlgorithmAES, Length: 32},
			mode:      "PAPER",
			expectErr: cerrors.InvalidArgument,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestMock()

			v, err := m.CreateVault(ctx, &driver.OCIVaultSpec{CompartmentID: testCompartment, DisplayName: "v"})
			require.NoError(t, err)

			info, err := m.CreateKey(ctx, &driver.OCIKeySpec{
				CompartmentID:  testCompartment,
				VaultID:        v.ID,
				DisplayName:    "k",
				Shape:          tc.shape,
				ProtectionMode: tc.mode,
			})
			if tc.expectErr != cerrors.OK {
				require.Error(t, err)
				assert.Equal(t, tc.expectErr, cerrors.GetCode(err))

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.expectMode, info.ProtectionMode)
			assert.Equal(t, StateEnabled, info.LifecycleState)
			assert.True(t, strings.HasPrefix(info.ID, "ocid1.key.oc1.iad."), "got %q", info.ID)
			assert.True(t, strings.HasPrefix(info.CurrentKeyVersion, "ocid1.keyversion.oc1.iad."),
				"got %q", info.CurrentKeyVersion)
		})
	}
}

func TestCreateKeyRequiresAnActiveVault(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()

	v, err := m.CreateVault(ctx, &driver.OCIVaultSpec{CompartmentID: testCompartment, DisplayName: "v"})
	require.NoError(t, err)

	_, err = m.ScheduleVaultDeletion(ctx, v.ID, "", "")
	require.NoError(t, err)

	shape := driver.OCIKeyShape{Algorithm: AlgorithmAES, Length: 32}

	_, err = m.CreateKey(ctx, &driver.OCIKeySpec{CompartmentID: testCompartment, VaultID: v.ID, DisplayName: "k", Shape: shape})
	assert.Equal(t, cerrors.FailedPrecondition, cerrors.GetCode(err))

	_, err = m.CreateKey(ctx, &driver.OCIKeySpec{
		CompartmentID: testCompartment, VaultID: "ocid1.vault.oc1.iad.x", DisplayName: "k", Shape: shape,
	})
	assert.Equal(t, cerrors.NotFound, cerrors.GetCode(err))

	_, err = m.CreateKey(ctx, &driver.OCIKeySpec{CompartmentID: testCompartment, DisplayName: "k", Shape: shape})
	assert.Equal(t, cerrors.FailedPrecondition, cerrors.GetCode(err), "the sole vault is pending")

	_, err = m.CreateKey(ctx, &driver.OCIKeySpec{CompartmentID: testCompartment, VaultID: v.ID, Shape: shape})
	assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err))
}

func TestListKeysFiltersByCompartmentAndVault(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()

	vaultA, _ := newVaultAndKey(t, m, testCompartment)
	vaultB, _ := newVaultAndKey(t, m, otherCompart)

	mine, err := m.ListKeys(ctx, testCompartment, vaultA)
	require.NoError(t, err)
	require.Len(t, mine, 1)
	assert.Equal(t, vaultA, mine[0].VaultID)

	byVault, err := m.ListKeys(ctx, otherCompart, vaultB)
	require.NoError(t, err)
	assert.Len(t, byVault, 1)

	crossed, err := m.ListKeys(ctx, testCompartment, vaultB)
	require.NoError(t, err)
	assert.Empty(t, crossed)
}

func TestKeyScheduledDeletionAndCancellation(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	_, keyID := newVaultAndKey(t, m, testCompartment)

	scheduled, err := m.ScheduleKeyDeletion(ctx, keyID, "", "")
	require.NoError(t, err)
	assert.Equal(t, StatePendingDeletion, scheduled.LifecycleState)
	assert.Equal(t, "2026-01-31T00:00:00Z", scheduled.TimeOfDeletion)

	_, err = m.ScheduleKeyDeletion(ctx, keyID, "", "")
	assert.Equal(t, cerrors.FailedPrecondition, cerrors.GetCode(err))

	// A key pending deletion cannot be rotated.
	_, err = m.CreateKeyVersion(ctx, keyID)
	assert.Equal(t, cerrors.FailedPrecondition, cerrors.GetCode(err))

	restored, err := m.CancelKeyDeletion(ctx, keyID, "")
	require.NoError(t, err)
	assert.Equal(t, StateEnabled, restored.LifecycleState)

	_, err = m.CancelKeyDeletion(ctx, keyID, "")
	assert.Equal(t, cerrors.FailedPrecondition, cerrors.GetCode(err))
}

func TestKeyRotationCreatesVersions(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	_, keyID := newVaultAndKey(t, m, testCompartment)

	first, err := m.GetKey(ctx, keyID)
	require.NoError(t, err)

	rotated, err := m.CreateKeyVersion(ctx, keyID)
	require.NoError(t, err)
	assert.NotEqual(t, first.CurrentKeyVersion, rotated.ID)

	after, err := m.GetKey(ctx, keyID)
	require.NoError(t, err)
	assert.Equal(t, rotated.ID, after.CurrentKeyVersion)

	versions, err := m.ListKeyVersions(ctx, keyID)
	require.NoError(t, err)
	require.Len(t, versions, 2)
	assert.Equal(t, first.CurrentKeyVersion, versions[0].ID)
	assert.Equal(t, rotated.ID, versions[1].ID)

	got, err := m.GetKeyVersion(ctx, keyID, rotated.ID)
	require.NoError(t, err)
	assert.Equal(t, keyID, got.KeyID)

	_, err = m.GetKeyVersion(ctx, keyID, "ocid1.keyversion.oc1.iad.missing")
	assert.Equal(t, cerrors.NotFound, cerrors.GetCode(err))

	_, err = m.ListKeyVersions(ctx, "ocid1.key.oc1.iad.missing")
	assert.Equal(t, cerrors.NotFound, cerrors.GetCode(err))
}

func TestUpdateAndMoveKey(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	_, keyID := newVaultAndKey(t, m, testCompartment)

	name := "renamed"

	got, err := m.UpdateKey(ctx, keyID, driver.OCIVaultUpdate{DisplayName: &name, FreeformTags: map[string]string{"a": "b"}})
	require.NoError(t, err)
	assert.Equal(t, "renamed", got.DisplayName)
	assert.Equal(t, "b", got.FreeformTags["a"])

	_, err = m.ChangeKeyCompartment(ctx, keyID, otherCompart, "")
	require.NoError(t, err)

	movedKey, err := m.GetKey(ctx, keyID)
	require.NoError(t, err)
	assert.Equal(t, otherCompart, movedKey.CompartmentID)

	assert.Equal(t, cerrors.InvalidArgument, errCode(m.ChangeKeyCompartment(ctx, keyID, "", "")))
	assert.Equal(t, cerrors.NotFound, errCode(m.ChangeKeyCompartment(ctx, "ocid1.key.oc1.iad.x", otherCompart, "")))

	_, err = m.UpdateKey(ctx, "ocid1.key.oc1.iad.x", driver.OCIVaultUpdate{})
	assert.Equal(t, cerrors.NotFound, cerrors.GetCode(err))

	_, err = m.GetKey(ctx, "ocid1.key.oc1.iad.x")
	assert.Equal(t, cerrors.NotFound, cerrors.GetCode(err))
}

// The KMS surface and the secret surface report different live states. Per the
// SDK's KeyLifecycleStateEnum a key and a key version are ENABLED and never
// ACTIVE, while a vault and a secret are ACTIVE and never ENABLED —
// terraform-provider-oci's oci_kms_key waits on ENABLED, so a key reporting
// ACTIVE hangs the apply.
func TestKeyStatesAreEnabledAndResourceStatesAreActive(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()

	v, err := m.CreateVault(ctx, &driver.OCIVaultSpec{CompartmentID: testCompartment, DisplayName: "v"})
	require.NoError(t, err)
	assert.Equal(t, StateActive, v.LifecycleState, "a vault is ACTIVE")

	k, err := m.CreateKey(ctx, &driver.OCIKeySpec{
		CompartmentID: testCompartment, VaultID: v.ID, DisplayName: "k",
		Shape: driver.OCIKeyShape{Algorithm: AlgorithmAES, Length: 32},
	})
	require.NoError(t, err)
	assert.Equal(t, StateEnabled, k.LifecycleState, "a key is ENABLED, never ACTIVE")

	kv, err := m.GetKeyVersion(ctx, k.ID, k.CurrentKeyVersion)
	require.NoError(t, err)
	assert.Equal(t, StateEnabled, kv.LifecycleState, "a key version is ENABLED, never ACTIVE")

	rotated, err := m.CreateKeyVersion(ctx, k.ID)
	require.NoError(t, err)
	assert.Equal(t, StateEnabled, rotated.LifecycleState, "a rotated key version is ENABLED")

	s, err := m.CreateOCISecret(ctx, &driver.OCISecretSpec{
		CompartmentID: testCompartment, VaultID: v.ID, KeyID: k.ID,
		Name: "s", Content: []byte("v"),
	})
	require.NoError(t, err)
	assert.Equal(t, StateActive, s.LifecycleState, "a secret is ACTIVE")

	// The two vocabularies stay distinct.
	assert.NotEqual(t, StateActive, StateEnabled)
}

// With no vault named, CreateKey and ListKeys resolve the tenancy's only
// vault, whatever its compartment or state, and refuse anything else.
func TestKeysWithoutAVaultResolveTheTenancysOnlyVault(t *testing.T) {
	ctx := t.Context()
	shape := driver.OCIKeyShape{Algorithm: AlgorithmAES, Length: 32}

	t.Run("no vault", func(t *testing.T) {
		m := newTestMock()

		_, err := m.CreateKey(ctx, &driver.OCIKeySpec{CompartmentID: testCompartment, DisplayName: "k", Shape: shape})
		assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err))

		_, err = m.ListKeys(ctx, testCompartment, "")
		assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err))
	})

	t.Run("sole vault in another compartment", func(t *testing.T) {
		m := newTestMock()
		vaultID, _ := newVaultAndKey(t, m, otherCompart)

		k, err := m.CreateKey(ctx, &driver.OCIKeySpec{CompartmentID: testCompartment, DisplayName: "k", Shape: shape})
		require.NoError(t, err)
		assert.Equal(t, vaultID, k.VaultID)
		assert.Equal(t, testCompartment, k.CompartmentID)

		keys, err := m.ListKeys(ctx, testCompartment, "")
		require.NoError(t, err)
		require.Len(t, keys, 1)
		assert.Equal(t, k.ID, keys[0].ID)
	})

	t.Run("sole vault pending deletion", func(t *testing.T) {
		m := newTestMock()
		vaultID, keyID := newVaultAndKey(t, m, testCompartment)

		_, err := m.ScheduleVaultDeletion(ctx, vaultID, "", "")
		require.NoError(t, err)

		_, err = m.CreateKey(ctx, &driver.OCIKeySpec{CompartmentID: testCompartment, DisplayName: "k", Shape: shape})
		assert.Equal(t, cerrors.FailedPrecondition, cerrors.GetCode(err))

		keys, err := m.ListKeys(ctx, testCompartment, "")
		require.NoError(t, err)
		require.Len(t, keys, 1)
		assert.Equal(t, keyID, keys[0].ID)
	})

	t.Run("several vaults", func(t *testing.T) {
		tests := []struct {
			name  string
			setup func(t *testing.T, m *Mock)
		}{
			{"two active in one compartment", func(t *testing.T, m *Mock) {
				newVaultAndKey(t, m, testCompartment)
				newVaultAndKey(t, m, testCompartment)
			}},
			{"one active, one pending", func(t *testing.T, m *Mock) {
				retired, _ := newVaultAndKey(t, m, testCompartment)
				_, err := m.ScheduleVaultDeletion(ctx, retired, "", "")
				require.NoError(t, err)
				newVaultAndKey(t, m, testCompartment)
			}},
			{"one per compartment", func(t *testing.T, m *Mock) {
				newVaultAndKey(t, m, testCompartment)
				newVaultAndKey(t, m, otherCompart)
			}},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				m := newTestMock()
				tc.setup(t, m)

				_, err := m.CreateKey(ctx, &driver.OCIKeySpec{CompartmentID: testCompartment, DisplayName: "k", Shape: shape})
				require.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err))
				assert.Contains(t, err.Error(), "--oci-kms-endpoint-domain")

				_, err = m.ListKeys(ctx, testCompartment, "")
				assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err))
			})
		}
	})
}

func TestCheckKeyEndpoint(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	own, key := newVaultAndKey(t, m, testCompartment)
	other, _ := newVaultAndKey(t, m, testCompartment)

	require.NoError(t, m.CheckKeyEndpoint(ctx, key, EndpointLabel(own)))
	require.NoError(t, m.CheckKeyEndpoint(ctx, "ocid1.key.oc1..none", EndpointLabel(own)), "the call it guards refuses an unknown key")

	for _, label := range []string{EndpointLabel(other), "nosuchvault"} {
		err := m.CheckKeyEndpoint(ctx, key, label)
		assert.True(t, cerrors.IsNotFound(err), "%s: %v", label, err)
	}
}
