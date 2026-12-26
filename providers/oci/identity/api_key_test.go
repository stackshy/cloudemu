package identity

import (
	"crypto/md5" //nolint:gosec // the OCI key fingerprint format
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// testPublicKey returns a new RSA key's PKIX DER and PEM.
func testPublicKey(t *testing.T, bits int) (der []byte, pemText string) {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, bits)
	require.NoError(t, err)

	der, err = x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)

	return der, string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
}

func newTestUser(t *testing.T, m *Mock) string {
	t.Helper()

	u, err := m.CreateOCIUser(t.Context(), driver.OCIPrincipalSpec{CompartmentID: config.DefaultTenancyOCID, Name: "signer", Description: "d"})
	require.NoError(t, err)

	return u.ID
}

func TestUploadAPIKeyFingerprint(t *testing.T) {
	m := newMock(t)
	userID := newTestUser(t, m)
	der, keyPEM := testPublicKey(t, 2048)

	info, err := m.UploadAPIKey(t.Context(), userID, keyPEM)
	require.NoError(t, err)

	sum := md5.Sum(der) //nolint:gosec // the OCI fingerprint format
	parts := make([]string, len(sum))

	for i, b := range sum {
		parts[i] = hex.EncodeToString([]byte{b})
	}

	want := strings.Join(parts, ":")

	assert.Equal(t, want, info.Fingerprint, "openssl md5 -c of the DER public key")
	assert.Equal(t, config.DefaultTenancyOCID+"/"+userID+"/"+want, info.KeyID)
	assert.Equal(t, userID, info.UserID)
	assert.Equal(t, lifecycleActive, info.LifecycleState)
	assert.Equal(t, "2026-08-08T12:00:00Z", info.TimeCreated)
	assert.Equal(t, keyPEM, info.KeyValue)

	pub, ok := m.SigningKey(t.Context(), info.KeyID)
	require.True(t, ok)
	assert.Equal(t, 2048, pub.N.BitLen())
}

func TestAPIKeyLifecycle(t *testing.T) {
	m := newMock(t)
	ctx := t.Context()
	userID := newTestUser(t, m)
	_, keyPEM := testPublicKey(t, 2048)

	info, err := m.UploadAPIKey(ctx, userID, keyPEM)
	require.NoError(t, err)

	_, err = m.UploadAPIKey(ctx, userID, keyPEM)
	assert.Equal(t, cerrors.AlreadyExists, cerrors.GetCode(err), "the same key twice")

	keys, err := m.ListAPIKeys(ctx, userID)
	require.NoError(t, err)
	require.Len(t, keys, 1)
	assert.Equal(t, info.Fingerprint, keys[0].Fingerprint)

	require.NoError(t, m.DeleteAPIKey(ctx, userID, info.Fingerprint))

	_, ok := m.SigningKey(ctx, info.KeyID)
	assert.False(t, ok, "a deleted key no longer signs")

	err = m.DeleteAPIKey(ctx, userID, info.Fingerprint)
	assert.Equal(t, cerrors.NotFound, cerrors.GetCode(err))
}

func TestUploadAPIKeyRejects(t *testing.T) {
	m := newMock(t)
	ctx := t.Context()
	userID := newTestUser(t, m)
	_, small := testPublicKey(t, 1024)
	_, good := testPublicKey(t, 2048)

	for name, c := range map[string]struct {
		user, key string
		code      cerrors.Code
	}{
		"not PEM":           {userID, "ssh-rsa AAAA", cerrors.InvalidArgument},
		"a private key":     {userID, "-----BEGIN RSA PRIVATE KEY-----\nAAAA\n-----END RSA PRIVATE KEY-----\n", cerrors.InvalidArgument},
		"under 2048 bits":   {userID, small, cerrors.InvalidArgument},
		"an unknown user":   {"ocid1.user.oc1..missing", good, cerrors.NotFound},
		"a broken PKIX key": {userID, "-----BEGIN PUBLIC KEY-----\nAAAA\n-----END PUBLIC KEY-----\n", cerrors.InvalidArgument},
	} {
		_, err := m.UploadAPIKey(ctx, c.user, c.key)
		assert.Equal(t, c.code, cerrors.GetCode(err), name)
	}

	_, err := m.ListAPIKeys(ctx, "ocid1.user.oc1..missing")
	assert.Equal(t, cerrors.NotFound, cerrors.GetCode(err))
}

func TestSigningKeyNeedsThisTenancy(t *testing.T) {
	m := newMock(t)
	userID := newTestUser(t, m)
	_, keyPEM := testPublicKey(t, 2048)

	info, err := m.UploadAPIKey(t.Context(), userID, keyPEM)
	require.NoError(t, err)

	for _, keyID := range []string{
		"ocid1.tenancy.oc1..other/" + userID + "/" + info.Fingerprint,
		config.DefaultTenancyOCID + "/" + userID,
		config.DefaultTenancyOCID + "/ocid1.user.oc1..other/" + info.Fingerprint,
		"",
	} {
		_, ok := m.SigningKey(t.Context(), keyID)
		assert.False(t, ok, keyID)
	}
}

func TestDeleteUserDropsAPIKeys(t *testing.T) {
	m := newMock(t)
	ctx := t.Context()
	userID := newTestUser(t, m)
	_, keyPEM := testPublicKey(t, 2048)

	info, err := m.UploadAPIKey(ctx, userID, keyPEM)
	require.NoError(t, err)

	require.NoError(t, m.DeleteOCIUser(ctx, userID))

	_, ok := m.SigningKey(ctx, info.KeyID)
	assert.False(t, ok, "a deleted user's key no longer signs")
}

func TestAPIKeysSurviveSnapshot(t *testing.T) {
	m := newMock(t)
	ctx := t.Context()
	userID := newTestUser(t, m)
	_, keyPEM := testPublicKey(t, 2048)

	info, err := m.UploadAPIKey(ctx, userID, keyPEM)
	require.NoError(t, err)

	snap, err := snapshottest.Take(ctx, m, snapshot.Options{})
	require.NoError(t, err)

	restored := newMock(t)
	require.NoError(t, restored.Restore(ctx, snap))

	_, ok := restored.SigningKey(ctx, info.KeyID)
	assert.True(t, ok, "a key uploaded before the restart still signs")

	keys, err := restored.ListAPIKeys(ctx, userID)
	require.NoError(t, err)
	assert.Equal(t, []driver.APIKeyInfo{*info}, keys)
}

func TestAPIKeysConcurrent(t *testing.T) {
	m := newMock(t)
	ctx := t.Context()
	userID := newTestUser(t, m)

	keys := make([]string, 4)
	for i := range keys {
		_, keys[i] = testPublicKey(t, 2048)
	}

	var wg sync.WaitGroup

	for _, keyPEM := range keys {
		wg.Go(func() {
			info, err := m.UploadAPIKey(ctx, userID, keyPEM)
			if assert.NoError(t, err) {
				_, ok := m.SigningKey(ctx, info.KeyID)
				assert.True(t, ok)
			}
		})
		wg.Go(func() {
			_, err := m.ListAPIKeys(ctx, userID)
			assert.NoError(t, err)
		})
	}

	wg.Wait()

	listed, err := m.ListAPIKeys(ctx, userID)
	require.NoError(t, err)
	assert.Len(t, listed, len(keys))
}
