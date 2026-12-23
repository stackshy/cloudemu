package keyvault

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"software.sslmate.com/src/go-pkcs12"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// testClockStart is newTestMock's fake clock start; certificates must be
// valid then or their secrets read as not yet valid.
var testClockStart = time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC) //nolint:gochecknoglobals // test fixture

func testLeaf(t *testing.T) (*rsa.PrivateKey, *x509.Certificate) {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(7), Subject: pkix.Name{CommonName: "leaf.example.com"},
		DNSNames:  []string{"leaf.example.com"},
		NotBefore: testClockStart.Add(-time.Hour), NotAfter: testClockStart.AddDate(1, 0, 0),
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)

	leaf, err := x509.ParseCertificate(der)
	require.NoError(t, err)

	return key, leaf
}

func secretValue(t *testing.T, m *Mock, vault, name string) *driver.KVSecret {
	t.Helper()

	s, err := m.GetKeyVaultSecret(context.Background(), vault, name, "")
	require.NoError(t, err)

	return s
}

func TestCreateCertificateSecretFormats(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	p := createParams()
	p.ContentType = ""
	_, err := m.CreateCertificate(ctx, "default", "dflt", p)
	require.NoError(t, err)

	s := secretValue(t, m, "default", "dflt")
	assert.Equal(t, contentTypePKCS12, s.ContentType)

	pfx, err := base64.StdEncoding.DecodeString(string(s.Value))
	require.NoError(t, err)

	key, leaf, err := pkcs12.Decode(pfx, "")
	require.NoError(t, err)
	assert.True(t, key.(*rsa.PrivateKey).PublicKey.Equal(leaf.PublicKey))

	p.ContentType = contentTypePEM
	_, err = m.CreateCertificate(ctx, "default", "pem", p)
	require.NoError(t, err)

	block, _ := pem.Decode(secretValue(t, m, "default", "pem").Value)
	require.NotNil(t, block)
	assert.Equal(t, "PRIVATE KEY", block.Type)

	p.ContentType = "text/plain"
	_, err = m.CreateCertificate(ctx, "default", "bad", p)
	assert.True(t, errors.IsInvalidArgument(err))
}

func TestImportCertificate(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	key, leaf := testLeaf(t)

	pfx, err := pkcs12.LegacyDES.Encode(key, leaf, nil, "pw")
	require.NoError(t, err)

	params := &driver.KVImportCertificateParams{
		Value: []byte(base64.StdEncoding.EncodeToString(pfx)), Password: "bad",
		Attributes: driver.KVAttributes{Enabled: true},
	}

	_, err = m.ImportCertificate(ctx, "default", "imp", params)
	assert.True(t, errors.IsInvalidArgument(err))

	params.Password = "pw"
	got, err := m.ImportCertificate(ctx, "default", "imp", params)
	require.NoError(t, err)
	assert.Equal(t, leaf.Raw, got.CER)
	assert.Equal(t, leaf.NotAfter.Unix(), got.Expires)

	var policy map[string]any
	require.NoError(t, json.Unmarshal(got.PolicyRaw, &policy))
	assert.Equal(t, "Unknown", policy["issuer"].(map[string]any)["name"])

	k, err := m.GetKey(ctx, "default", "imp", got.Version)
	require.NoError(t, err)
	assert.True(t, k.Managed)

	keyDER, _ := x509.MarshalPKCS8PrivateKey(key)
	pemValue := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leaf.Raw})

	_, err = m.ImportCertificate(ctx, "default", "pem", &driver.KVImportCertificateParams{Value: pemValue, ContentType: contentTypePEM})
	assert.True(t, errors.IsInvalidArgument(err), "PEM without a key")

	pemValue = append(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), pemValue...)
	_, err = m.ImportCertificate(ctx, "default", "pem", &driver.KVImportCertificateParams{Value: pemValue, ContentType: contentTypePEM})
	require.NoError(t, err)

	// SDKs and azurerm send the PEM file base64-encoded.
	encoded := []byte(base64.StdEncoding.EncodeToString(pemValue))
	_, err = m.ImportCertificate(ctx, "default", "pem", &driver.KVImportCertificateParams{Value: encoded, ContentType: contentTypePEM})
	require.NoError(t, err)

	_, err = m.DeleteCertificate(ctx, "default", "pem")
	require.NoError(t, err)

	_, err = m.ImportCertificate(ctx, "default", "pem", &driver.KVImportCertificateParams{Value: pemValue, ContentType: contentTypePEM})
	assert.True(t, errors.IsAlreadyExists(err), "import over a soft-deleted name")
}

func TestUpdateCertificate(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	c, err := m.CreateCertificate(ctx, "default", "u", createParams())
	require.NoError(t, err)

	off := false
	got, err := m.UpdateCertificate(ctx, "default", "u", "", &driver.KVCertificatePatch{
		Enabled: &off, Tags: map[string]string{"a": "b"}, SetTags: true,
	})
	require.NoError(t, err)
	assert.False(t, got.Enabled)
	assert.Equal(t, map[string]string{"a": "b"}, got.Tags)

	k, err := m.GetKey(ctx, "default", "u", c.Version)
	require.NoError(t, err)
	assert.False(t, k.Enabled, "backing key disabled with the certificate")

	pol, err := m.UpdateCertificatePolicy(ctx, "default", "u", []byte(`{"secret_props":{"contentType":"application/x-pem-file"}}`))
	require.NoError(t, err)
	assert.JSONEq(t, `{"issuer":{"name":"Self"},"secret_props":{"contentType":"application/x-pem-file"}}`, string(pol))

	_, err = m.UpdateCertificatePolicy(ctx, "default", "u", []byte(`not json`))
	assert.True(t, errors.IsInvalidArgument(err))

	_, err = m.UpdateCertificate(ctx, "default", "nope", "", &driver.KVCertificatePatch{})
	assert.True(t, errors.IsNotFound(err))
}

func TestCertificateBackupRestore(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	c, err := m.CreateCertificate(ctx, "default", "bk", createParams())
	require.NoError(t, err)

	blob, err := m.BackupCertificate(ctx, "default", "bk")
	require.NoError(t, err)

	_, err = m.RestoreCertificate(ctx, "default", blob)
	assert.True(t, errors.IsAlreadyExists(err))

	got, err := m.RestoreCertificate(ctx, "other", blob)
	require.NoError(t, err)
	assert.Equal(t, c.Version, got.Version)
	assert.Equal(t, c.CER, got.CER)

	s := secretValue(t, m, "other", "bk")
	assert.True(t, s.Managed)
	assert.Equal(t, secretValue(t, m, "default", "bk").Value, s.Value)

	_, err = m.DeleteCertificate(ctx, "default", "bk")
	require.NoError(t, err)

	_, err = m.RestoreCertificate(ctx, "default", blob)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "deleted but recoverable")

	require.NoError(t, m.PurgeDeletedCertificate(ctx, "default", "bk"))

	_, err = m.RestoreCertificate(ctx, "default", blob)
	require.NoError(t, err)

	_, err = m.RestoreCertificate(ctx, "default", []byte(`{"certificate":{"name":"x"}}`))
	assert.True(t, errors.IsInvalidArgument(err))

	_, err = m.BackupCertificate(ctx, "default", "missing")
	assert.True(t, errors.IsNotFound(err))
}

func TestImportedCertificateSurvivesSnapshot(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	key, leaf := testLeaf(t)

	pfx, err := pkcs12.LegacyDES.Encode(key, leaf, nil, "")
	require.NoError(t, err)

	c, err := m.ImportCertificate(ctx, "default", "snap", &driver.KVImportCertificateParams{
		Value: []byte(base64.StdEncoding.EncodeToString(pfx)), Attributes: driver.KVAttributes{Enabled: true},
	})
	require.NoError(t, err)

	data, err := m.Snapshot(ctx, true)
	require.NoError(t, err)

	fresh := newTestMock()
	require.NoError(t, fresh.Restore(ctx, data))

	got, err := fresh.GetCertificate(ctx, "default", "snap", "")
	require.NoError(t, err)
	assert.Equal(t, c.Version, got.Version)
	assert.JSONEq(t, string(c.PolicyRaw), string(got.PolicyRaw))
	assert.Equal(t, secretValue(t, m, "default", "snap").Value, secretValue(t, fresh, "default", "snap").Value)
}

func TestImportPFXWithCAFirst(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	key, leaf := testLeaf(t)
	otherKey, ca := testLeaf(t)

	// The CA sits in the first certificate bag; the key belongs to the leaf.
	pfx, err := pkcs12.LegacyDES.Encode(key, ca, []*x509.Certificate{leaf}, "")
	require.NoError(t, err)

	got, err := m.ImportCertificate(ctx, "default", "cafirst", &driver.KVImportCertificateParams{
		Value: []byte(base64.StdEncoding.EncodeToString(pfx)), Attributes: driver.KVAttributes{Enabled: true},
	})
	require.NoError(t, err)
	assert.Equal(t, leaf.Raw, got.CER)

	// No certificate matches the key.
	pfx, err = pkcs12.LegacyDES.Encode(otherKey, leaf, nil, "")
	require.NoError(t, err)

	_, err = m.ImportCertificate(ctx, "default", "nomatch", &driver.KVImportCertificateParams{
		Value: []byte(base64.StdEncoding.EncodeToString(pfx)),
	})
	assert.True(t, errors.IsInvalidArgument(err))
}

func TestConcurrentCertificateWritesKeepVersionsAligned(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	key, leaf := testLeaf(t)

	pfx, err := pkcs12.LegacyDES.Encode(key, leaf, nil, "")
	require.NoError(t, err)

	value := []byte(base64.StdEncoding.EncodeToString(pfx))

	const writers = 8

	var wg sync.WaitGroup

	for i := range writers {
		wg.Add(1)

		go func(i int) {
			defer wg.Done()

			if i%2 == 0 {
				_, _ = m.CreateCertificate(ctx, "default", "race", createParams())
				return
			}

			_, _ = m.ImportCertificate(ctx, "default", "race", &driver.KVImportCertificateParams{
				Value: value, Attributes: driver.KVAttributes{Enabled: true},
			})
		}(i)
	}

	wg.Wait()

	certs, err := m.ListCertificateVersions(ctx, "default", "race")
	require.NoError(t, err)

	secrets, err := m.ListKeyVaultSecretVersions(ctx, "default", "race")
	require.NoError(t, err)

	keys, err := m.ListKeyVersions(ctx, "default", "race")
	require.NoError(t, err)

	assert.Len(t, certs, writers)
	assert.Len(t, secrets, writers)
	assert.Len(t, keys, writers)

	current := 0

	for i := range certs {
		if c, _ := m.GetCertificate(ctx, "default", "race", certs[i].Version); c != nil {
			current++
		}
	}

	assert.Equal(t, writers, current)
}

func TestRestoreCertificateDoesNotOverwriteSecret(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, err := m.CreateCertificate(ctx, "default", "rs", createParams())
	require.NoError(t, err)

	blob, err := m.BackupCertificate(ctx, "default", "rs")
	require.NoError(t, err)

	_, err = m.SetKeyVaultSecret(ctx, "other", "rs", driver.KVSetParams{Value: []byte("mine"), Attributes: driver.KVAttributes{Enabled: true}})
	require.NoError(t, err)

	_, err = m.RestoreCertificate(ctx, "other", blob)
	assert.True(t, errors.IsAlreadyExists(err))

	s := secretValue(t, m, "other", "rs")
	assert.Equal(t, []byte("mine"), s.Value)

	_, err = m.GetCertificate(ctx, "other", "rs", "")
	assert.True(t, errors.IsNotFound(err), "no half-restored certificate")
}
