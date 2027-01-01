package keyvault

import (
	"context"
	"regexp"
	"testing"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var hex32 = regexp.MustCompile(`^[0-9a-f]{32}$`)

func TestObjectNameValidation(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	long := make([]byte, 128)
	for i := range long {
		long[i] = 'a'
	}

	tests := []struct {
		name string
		ok   bool
	}{
		{"valid-Name-1", true},
		{string(long[:127]), true},
		{string(long), false},
		{"", false},
		{"under_score", false},
		{"dot.name", false},
		{"sp ace", false},
	}

	for _, tc := range tests {
		// Separate vaults: a certificate cannot share its name with a secret or key.
		_, sErr := m.SetKeyVaultSecret(ctx, "vs", tc.name, enabledSecret())
		_, kErr := m.CreateKey(ctx, "vk", tc.name, &driver.KVCreateKeyParams{Kty: "EC", Curve: "P-256"})
		_, cErr := m.CreateCertificate(ctx, "vc", tc.name, createParams())

		for _, err := range []error{sErr, kErr, cErr} {
			if tc.ok {
				// Only the 127-char name is expensive to build; all must succeed.
				require.NoError(t, err, tc.name)
				continue
			}

			require.Error(t, err, tc.name)
			assert.True(t, errors.IsInvalidArgument(err))
			assert.Contains(t, err.Error(), "invalid name")
		}
	}
}

func TestSecretVersionIDsAre32Hex(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	first, err := m.SetKeyVaultSecret(ctx, "v", "s", enabledSecret())
	require.NoError(t, err)

	second, err := m.SetKeyVaultSecret(ctx, "v", "s", enabledSecret())
	require.NoError(t, err)

	assert.Regexp(t, hex32, first.Version)
	assert.Regexp(t, hex32, second.Version)
	assert.NotEqual(t, first.Version, second.Version)

	info := createTestSecret(t, m, "portable", "x")
	got, err := m.GetSecretValue(ctx, info.Name, "")
	require.NoError(t, err)
	assert.Regexp(t, hex32, got.VersionID)
}

func TestListsAreSortedByName(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	for _, n := range []string{"c", "a", "d", "b"} {
		_, err := m.SetKeyVaultSecret(ctx, "v", n, enabledSecret())
		require.NoError(t, err)
	}

	got, err := m.ListKeyVaultSecrets(ctx, "v")
	require.NoError(t, err)

	names := make([]string, len(got))
	for i := range got {
		names[i] = got[i].Name
	}

	assert.Equal(t, []string{"a", "b", "c", "d"}, names)
}

func TestVaultPutRequiresTenantID(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	cfg := sampleVaultConfig("kv-notenant", "s1", "rg")
	cfg.Properties.TenantID = ""

	_, err := m.CreateOrUpdateVault(ctx, cfg)
	require.Error(t, err)
	assert.True(t, errors.IsInvalidArgument(err))
	assert.Contains(t, err.Error(), "tenantId")

	_, err = m.GetVault(ctx, "kv-notenant")
	assert.True(t, errors.IsNotFound(err), "a rejected create must not leave a vault behind")
}

func TestCheckVaultNameAvailability(t *testing.T) {
	ctx := context.Background()
	m, _ := newClockedMock()

	got := m.CheckVaultNameAvailability(ctx, "free-name")
	assert.True(t, got.Available)
	assert.Empty(t, got.Reason)

	for _, bad := range []string{"ab", "1abc", "abc-", "a--b", "has_underscore", "waytoolongvaultnamethatexceeds"} {
		got = m.CheckVaultNameAvailability(ctx, bad)
		assert.False(t, got.Available, bad)
		assert.Equal(t, "AccountNameInvalid", got.Reason, bad)
		assert.NotEmpty(t, got.Message)
	}

	_, err := m.CreateOrUpdateVault(ctx, plainVault("taken"))
	require.NoError(t, err)

	got = m.CheckVaultNameAvailability(ctx, "taken")
	assert.False(t, got.Available)
	assert.Equal(t, "AlreadyExists", got.Reason)

	require.NoError(t, m.DeleteVault(ctx, "taken"))

	got = m.CheckVaultNameAvailability(ctx, "taken")
	assert.False(t, got.Available, "a soft-deleted vault still holds its name")
	assert.Equal(t, "AlreadyExists", got.Reason)

	require.NoError(t, m.PurgeDeletedVault(ctx, "s1", "westus2", "taken"))
	assert.True(t, m.CheckVaultNameAvailability(ctx, "taken").Available)
}

func TestKeyBackupRestore(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	v1, err := m.CreateKey(ctx, "v", "k", &driver.KVCreateKeyParams{Kty: "EC", Curve: "P-256", Attributes: driver.KVKeyAttributes{Enabled: true}})
	require.NoError(t, err)

	v2, err := m.RotateKey(ctx, "v", "k")
	require.NoError(t, err)

	blob, err := m.BackupKey(ctx, "v", "k")
	require.NoError(t, err)

	_, err = m.RestoreKey(ctx, "v", blob)
	require.Error(t, err)
	assert.True(t, errors.IsAlreadyExists(err), "restoring over a live key conflicts")

	_, err = m.DeleteKey(ctx, "v", "k")
	require.NoError(t, err)

	_, err = m.RestoreKey(ctx, "v", blob)
	assert.True(t, errors.IsAlreadyExists(err), "restoring over a soft-deleted key conflicts")

	require.NoError(t, m.PurgeDeletedKey(ctx, "v", "k"))

	got, err := m.RestoreKey(ctx, "v", blob)
	require.NoError(t, err)
	assert.Equal(t, v2.Version, got.Version, "current version is preserved")

	versions, err := m.ListKeyVersions(ctx, "v", "k")
	require.NoError(t, err)
	require.Len(t, versions, 2)
	assert.ElementsMatch(t, []string{v1.Version, v2.Version}, []string{versions[0].Version, versions[1].Version})

	// A different vault can restore the same blob.
	_, err = m.RestoreKey(ctx, "other", blob)
	require.NoError(t, err)

	_, err = m.BackupKey(ctx, "v", "missing")
	assert.True(t, errors.IsNotFound(err))

	for _, bad := range [][]byte{nil, []byte("not json"), []byte(`{"name":"x"}`)} {
		_, err = m.RestoreKey(ctx, "v", bad)
		assert.True(t, errors.IsInvalidArgument(err))
	}
}

func TestCertificateDeleteCascadesToManagedSecretAndKey(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	_, err := m.CreateCertificate(ctx, "v", "cert", createParams())
	require.NoError(t, err)

	_, err = m.GetKeyVaultSecret(ctx, "v", "cert", "")
	require.NoError(t, err)

	_, err = m.GetKey(ctx, "v", "cert", "")
	require.NoError(t, err)

	_, err = m.DeleteCertificate(ctx, "v", "cert")
	require.NoError(t, err)

	_, err = m.GetKeyVaultSecret(ctx, "v", "cert", "")
	assert.True(t, errors.IsNotFound(err), "backing secret is deleted with the certificate")

	_, err = m.GetKey(ctx, "v", "cert", "")
	assert.True(t, errors.IsNotFound(err), "backing key is deleted with the certificate")

	ds, err := m.ListDeletedKeyVaultSecrets(ctx, "v")
	require.NoError(t, err)
	assert.Len(t, ds, 1)

	_, err = m.RecoverDeletedCertificate(ctx, "v", "cert")
	require.NoError(t, err)

	_, err = m.GetKeyVaultSecret(ctx, "v", "cert", "")
	require.NoError(t, err, "recover restores the secret")

	_, err = m.GetKey(ctx, "v", "cert", "")
	require.NoError(t, err, "recover restores the key")

	_, err = m.DeleteCertificate(ctx, "v", "cert")
	require.NoError(t, err)
	require.NoError(t, m.PurgeDeletedCertificate(ctx, "v", "cert"))

	ds, _ = m.ListDeletedKeyVaultSecrets(ctx, "v")
	assert.Empty(t, ds, "purge removes the backing secret")

	dk, _ := m.ListDeletedKeys(ctx, "v")
	assert.Empty(t, dk, "purge removes the backing key")
}

func TestCertificateDeleteLeavesUnrelatedSecret(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	_, err := m.SetKeyVaultSecret(ctx, "v", "plain", enabledSecret())
	require.NoError(t, err)

	_, err = m.CreateCertificate(ctx, "v", "cert", createParams())
	require.NoError(t, err)

	_, err = m.DeleteCertificate(ctx, "v", "cert")
	require.NoError(t, err)

	_, err = m.GetKeyVaultSecret(ctx, "v", "plain", "")
	require.NoError(t, err)
}

func TestCertificateIssuers(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	_, err := m.GetCertificateIssuer(ctx, "v", "iss")
	assert.True(t, errors.IsNotFound(err))

	_, err = m.SetCertificateIssuer(ctx, "v", &driver.KVCertificateIssuer{Name: "iss"})
	assert.True(t, errors.IsInvalidArgument(err), "provider is required")

	_, err = m.SetCertificateIssuer(ctx, "v", &driver.KVCertificateIssuer{Name: "bad_name", Provider: "Test"})
	assert.True(t, errors.IsInvalidArgument(err))

	in := &driver.KVCertificateIssuer{
		Name: "iss", Provider: "Test", AccountID: "acct", Password: "pw", OrgID: "org", Enabled: true,
		AdminContacts: []driver.KVAdminContact{{FirstName: "A", Email: "a@b.c"}},
	}

	created, err := m.SetCertificateIssuer(ctx, "v", in)
	require.NoError(t, err)
	assert.Equal(t, "acct", created.AccountID)

	in.Provider = "DigiCert"

	updated, err := m.SetCertificateIssuer(ctx, "v", in)
	require.NoError(t, err)
	assert.Equal(t, created.Created, updated.Created, "creation time survives a replace")

	_, err = m.SetCertificateIssuer(ctx, "other", &driver.KVCertificateIssuer{Name: "aaa", Provider: "Test"})
	require.NoError(t, err)

	list, err := m.ListCertificateIssuers(ctx, "v")
	require.NoError(t, err)
	require.Len(t, list, 1, "issuers are per vault")
	assert.Equal(t, "DigiCert", list[0].Provider)

	del, err := m.DeleteCertificateIssuer(ctx, "v", "iss")
	require.NoError(t, err)
	assert.Equal(t, "iss", del.Name)

	_, err = m.DeleteCertificateIssuer(ctx, "v", "iss")
	assert.True(t, errors.IsNotFound(err))
}

func TestCertificateContacts(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	_, err := m.GetCertificateContacts(ctx, "v")
	assert.True(t, errors.IsNotFound(err))

	_, err = m.DeleteCertificateContacts(ctx, "v")
	assert.True(t, errors.IsNotFound(err))

	set, err := m.SetCertificateContacts(ctx, "v", []driver.KVCertificateContact{{Email: "a@b.c", Name: "A"}})
	require.NoError(t, err)
	require.Len(t, set, 1)

	got, err := m.GetCertificateContacts(ctx, "v")
	require.NoError(t, err)
	assert.Equal(t, set, got)

	_, err = m.GetCertificateContacts(ctx, "other")
	assert.True(t, errors.IsNotFound(err), "contacts are per vault")

	_, err = m.DeleteCertificateContacts(ctx, "v")
	require.NoError(t, err)

	_, err = m.GetCertificateContacts(ctx, "v")
	assert.True(t, errors.IsNotFound(err))
}

func TestIssuersAndContactsSurviveSnapshot(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	_, err := m.SetCertificateIssuer(ctx, "v", &driver.KVCertificateIssuer{Name: "iss", Provider: "Test", Enabled: true})
	require.NoError(t, err)

	_, err = m.SetCertificateContacts(ctx, "v", []driver.KVCertificateContact{{Email: "a@b.c"}})
	require.NoError(t, err)

	data, err := snapshottest.Take(ctx, m, snapshot.Options{IncludeBodies: true})
	require.NoError(t, err)

	fresh := newTestMock()
	require.NoError(t, fresh.Restore(ctx, data))

	in, err := fresh.GetCertificateIssuer(ctx, "v", "iss")
	require.NoError(t, err)
	assert.Equal(t, "Test", in.Provider)

	contacts, err := fresh.GetCertificateContacts(ctx, "v")
	require.NoError(t, err)
	require.Len(t, contacts, 1)
}
