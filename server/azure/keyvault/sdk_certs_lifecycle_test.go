package keyvault_test

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1" //nolint:gosec // x5t is the SHA-1 thumbprint by Key Vault's definition
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azcertificates"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azsecrets"
	"software.sslmate.com/src/go-pkcs12"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

type certEnv struct {
	ts *httptest.Server
}

func newCertEnv(t *testing.T) *certEnv {
	t.Helper()

	cloud := cloudemu.NewAzure()
	ts := httptest.NewTLSServer(azureserver.New(azureserver.Drivers{KeyVault: cloud.KeyVault}))
	t.Cleanup(ts.Close)

	return &certEnv{ts: ts}
}

func (e *certEnv) certs(t *testing.T, vault string) *azcertificates.Client {
	t.Helper()

	c, err := azcertificates.NewClient(e.ts.URL+"/"+vault, sdkconfig.AzureCredential(), &azcertificates.ClientOptions{
		ClientOptions:                        azcore.ClientOptions{Transport: e.ts.Client(), Retry: policy.RetryOptions{MaxRetries: -1}},
		DisableChallengeResourceVerification: true,
	})
	if err != nil {
		t.Fatalf("azcertificates.NewClient: %v", err)
	}

	return c
}

func (e *certEnv) secrets(t *testing.T, vault string) *azsecrets.Client {
	t.Helper()

	c, err := azsecrets.NewClient(e.ts.URL+"/"+vault, sdkconfig.AzureCredential(), &azsecrets.ClientOptions{
		ClientOptions:                        azcore.ClientOptions{Transport: e.ts.Client(), Retry: policy.RetryOptions{MaxRetries: -1}},
		DisableChallengeResourceVerification: true,
	})
	if err != nil {
		t.Fatalf("azsecrets.NewClient: %v", err)
	}

	return c
}

func selfSignedCertPolicy(contentType string) *azcertificates.CertificatePolicy {
	return &azcertificates.CertificatePolicy{
		IssuerParameters: &azcertificates.IssuerParameters{Name: to.Ptr("Self")},
		KeyProperties: &azcertificates.KeyProperties{
			Exportable: to.Ptr(true), KeyType: to.Ptr(azcertificates.KeyTypeRSA), KeySize: to.Ptr[int32](2048),
		},
		SecretProperties: &azcertificates.SecretProperties{ContentType: to.Ptr(contentType)},
		X509CertificateProperties: &azcertificates.X509CertificateProperties{
			Subject: to.Ptr("CN=app.example.com"), ValidityInMonths: to.Ptr[int32](12),
		},
	}
}

// keyMatches reports whether priv is the private half of cert's public key.
func keyMatches(priv any, cert *x509.Certificate) bool {
	signer, ok := priv.(crypto.Signer)
	if !ok {
		return false
	}

	pub, ok := cert.PublicKey.(interface{ Equal(crypto.PublicKey) bool })

	return ok && pub.Equal(signer.Public())
}

func createCert(t *testing.T, c *azcertificates.Client, name, contentType string) azcertificates.Certificate {
	t.Helper()

	ctx := context.Background()

	if _, err := c.CreateCertificate(ctx, name, azcertificates.CreateCertificateParameters{
		CertificatePolicy: selfSignedCertPolicy(contentType),
	}, nil); err != nil {
		t.Fatalf("CreateCertificate(%s): %v", name, err)
	}

	got, err := c.GetCertificate(ctx, name, "", nil)
	if err != nil {
		t.Fatalf("GetCertificate(%s): %v", name, err)
	}

	return got.Certificate
}

func TestSDKCertificateSecretIsPFX(t *testing.T) {
	env := newCertEnv(t)
	ctx := context.Background()

	cert := createCert(t, env.certs(t, "default"), "pfx-cert", "application/x-pkcs12")

	sec, err := env.secrets(t, "default").GetSecret(ctx, "pfx-cert", "", nil)
	if err != nil {
		t.Fatalf("GetSecret: %v", err)
	}

	if *sec.ContentType != "application/x-pkcs12" {
		t.Fatalf("content type = %q", *sec.ContentType)
	}

	pfx, err := base64.StdEncoding.DecodeString(*sec.Value)
	if err != nil {
		t.Fatalf("secret value is not base64: %v", err)
	}

	key, leaf, _, err := pkcs12.DecodeChain(pfx, "")
	if err != nil {
		t.Fatalf("decode PFX with empty password: %v", err)
	}

	if string(leaf.Raw) != string(cert.CER) {
		t.Fatal("PFX certificate differs from the certificate bundle's cer")
	}

	if !keyMatches(key, leaf) {
		t.Fatal("PFX private key does not match the certificate")
	}
}

func TestSDKCertificateSecretIsPEM(t *testing.T) {
	env := newCertEnv(t)
	ctx := context.Background()

	cert := createCert(t, env.certs(t, "default"), "pem-cert", "application/x-pem-file")

	sec, err := env.secrets(t, "default").GetSecret(ctx, "pem-cert", "", nil)
	if err != nil {
		t.Fatalf("GetSecret: %v", err)
	}

	if *sec.ContentType != "application/x-pem-file" {
		t.Fatalf("content type = %q", *sec.ContentType)
	}

	keyBlock, rest := pem.Decode([]byte(*sec.Value))
	if keyBlock == nil || keyBlock.Type != "PRIVATE KEY" {
		t.Fatalf("first PEM block = %v, want PRIVATE KEY", keyBlock)
	}

	certBlock, _ := pem.Decode(rest)
	if certBlock == nil || certBlock.Type != "CERTIFICATE" || string(certBlock.Bytes) != string(cert.CER) {
		t.Fatal("second PEM block is not the certificate")
	}

	key, err := x509.ParsePKCS8PrivateKey(keyBlock.Bytes)
	if err != nil {
		t.Fatalf("parse key: %v", err)
	}

	leaf, _ := x509.ParseCertificate(certBlock.Bytes)
	if !keyMatches(key, leaf) {
		t.Fatal("PEM private key does not match the certificate")
	}
}

// issuedChain returns a CA and a leaf it signed, with the leaf's key.
func issuedChain(t *testing.T, leafKey crypto.Signer) (ca, leaf *x509.Certificate) {
	t.Helper()

	caKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	caTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Test CA"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(1, 0, 0),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}

	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}

	ca, _ = x509.ParseCertificate(caDER)

	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "imported.example.com"},
		DNSNames:  []string{"imported.example.com"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(0, 6, 0),
		KeyUsage: x509.KeyUsageDigitalSignature,
	}

	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, ca, leafKey.Public(), caKey)
	if err != nil {
		t.Fatal(err)
	}

	leaf, _ = x509.ParseCertificate(leafDER)

	return ca, leaf
}

func TestSDKImportCertificatePFX(t *testing.T) {
	env := newCertEnv(t)
	ctx := context.Background()
	certs := env.certs(t, "default")

	leafKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}

	ca, leaf := issuedChain(t, leafKey)

	pfx, err := pkcs12.Modern2023.Encode(leafKey, leaf, []*x509.Certificate{ca}, "s3cret")
	if err != nil {
		t.Fatal(err)
	}

	b64 := base64.StdEncoding.EncodeToString(pfx)

	_, err = certs.ImportCertificate(ctx, "imported", azcertificates.ImportCertificateParameters{
		Base64EncodedCertificate: to.Ptr(b64), Password: to.Ptr("wrong"),
	}, nil)
	if statusCodeOf(err) != http.StatusBadRequest {
		t.Fatalf("import with the wrong password: %v, want 400", err)
	}

	resp, err := certs.ImportCertificate(ctx, "imported", azcertificates.ImportCertificateParameters{
		Base64EncodedCertificate: to.Ptr(b64), Password: to.Ptr("s3cret"),
		Tags: map[string]*string{"env": to.Ptr("test")},
	}, nil)
	if err != nil {
		t.Fatalf("ImportCertificate: %v", err)
	}

	sum := sha1.Sum(leaf.Raw) //nolint:gosec // x5t
	if string(resp.X509Thumbprint) != string(sum[:]) || string(resp.CER) != string(leaf.Raw) {
		t.Fatal("imported bundle does not carry the leaf certificate")
	}

	if resp.Policy == nil || resp.Policy.IssuerParameters == nil || *resp.Policy.IssuerParameters.Name != "Unknown" {
		t.Fatalf("imported policy issuer = %+v, want Unknown", resp.Policy)
	}

	if *resp.Policy.X509CertificateProperties.Subject != "CN=imported.example.com" {
		t.Fatalf("policy subject = %q", *resp.Policy.X509CertificateProperties.Subject)
	}

	sec, err := env.secrets(t, "default").GetSecret(ctx, "imported", "", nil)
	if err != nil {
		t.Fatalf("GetSecret: %v", err)
	}

	raw, _ := base64.StdEncoding.DecodeString(*sec.Value)

	key, gotLeaf, chain, err := pkcs12.DecodeChain(raw, "")
	if err != nil {
		t.Fatalf("decode secret PFX: %v", err)
	}

	if !keyMatches(key, gotLeaf) || string(gotLeaf.Raw) != string(leaf.Raw) {
		t.Fatal("secret PFX does not hold the imported key and certificate")
	}

	if len(chain) != 1 || string(chain[0].Raw) != string(ca.Raw) {
		t.Fatalf("secret PFX chain has %d certificates, want the CA", len(chain))
	}
}

func TestSDKImportCertificatePEM(t *testing.T) {
	env := newCertEnv(t)
	ctx := context.Background()
	certs := env.certs(t, "default")

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	_, leaf := issuedChain(t, leafKey)
	keyDER, _ := x509.MarshalPKCS8PrivateKey(leafKey)
	certPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leaf.Raw}))
	keyPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}))
	pemPolicy := &azcertificates.CertificatePolicy{
		SecretProperties: &azcertificates.SecretProperties{ContentType: to.Ptr("application/x-pem-file")},
	}

	_, err = certs.ImportCertificate(ctx, "pem-imported", azcertificates.ImportCertificateParameters{
		Base64EncodedCertificate: to.Ptr(certPEM), CertificatePolicy: pemPolicy,
	}, nil)
	if statusCodeOf(err) != http.StatusBadRequest {
		t.Fatalf("PEM without a private key: %v, want 400", err)
	}

	_, err = certs.ImportCertificate(ctx, "pem-imported", azcertificates.ImportCertificateParameters{
		Base64EncodedCertificate: to.Ptr(keyPEM + certPEM),
	}, nil)
	if statusCodeOf(err) != http.StatusBadRequest {
		t.Fatalf("PEM content under the default PKCS#12 content type: %v, want 400", err)
	}

	resp, err := certs.ImportCertificate(ctx, "pem-imported", azcertificates.ImportCertificateParameters{
		Base64EncodedCertificate: to.Ptr(keyPEM + certPEM), CertificatePolicy: pemPolicy,
	}, nil)
	if err != nil {
		t.Fatalf("ImportCertificate(PEM): %v", err)
	}

	if *resp.Policy.KeyProperties.KeyType != azcertificates.KeyTypeEC {
		t.Fatalf("policy kty = %v, want EC", *resp.Policy.KeyProperties.KeyType)
	}

	sec, err := env.secrets(t, "default").GetSecret(ctx, "pem-imported", "", nil)
	if err != nil {
		t.Fatalf("GetSecret: %v", err)
	}

	if !strings.HasPrefix(*sec.Value, "-----BEGIN PRIVATE KEY-----") || !strings.Contains(*sec.Value, certPEM) {
		t.Fatalf("PEM secret = %q", *sec.Value)
	}
}

func TestSDKUpdateCertificateAndPolicy(t *testing.T) {
	env := newCertEnv(t)
	ctx := context.Background()
	certs := env.certs(t, "default")

	createCert(t, certs, "upd", "application/x-pkcs12")

	resp, err := certs.UpdateCertificate(ctx, "upd", "", azcertificates.UpdateCertificateParameters{
		Tags:                  map[string]*string{"env": to.Ptr("prod")},
		CertificateAttributes: &azcertificates.CertificateAttributes{Enabled: to.Ptr(false)},
	}, nil)
	if err != nil {
		t.Fatalf("UpdateCertificate: %v", err)
	}

	if *resp.Tags["env"] != "prod" || *resp.Attributes.Enabled {
		t.Fatalf("updated tags=%v enabled=%v", resp.Tags, *resp.Attributes.Enabled)
	}

	pager := env.secrets(t, "default").NewListSecretPropertiesVersionsPager("upd", nil)

	page, err := pager.NextPage(ctx)
	if err != nil || len(page.Value) != 1 || *page.Value[0].Attributes.Enabled {
		t.Fatalf("backing secret version not disabled with the certificate: %v", err)
	}

	pol, err := certs.UpdateCertificatePolicy(ctx, "upd", azcertificates.CertificatePolicy{
		SecretProperties: &azcertificates.SecretProperties{ContentType: to.Ptr("application/x-pem-file")},
	}, nil)
	if err != nil {
		t.Fatalf("UpdateCertificatePolicy: %v", err)
	}

	if *pol.SecretProperties.ContentType != "application/x-pem-file" || *pol.X509CertificateProperties.Subject != "CN=app.example.com" {
		t.Fatalf("policy after update = %+v", pol.CertificatePolicy)
	}

	_, err = certs.UpdateCertificate(ctx, "missing", "", azcertificates.UpdateCertificateParameters{}, nil)
	if statusCodeOf(err) != http.StatusNotFound {
		t.Fatalf("update of a missing certificate: %v, want 404", err)
	}
}

func TestSDKCertificateBackupRestore(t *testing.T) {
	env := newCertEnv(t)
	ctx := context.Background()
	src := env.certs(t, "default")
	dst := env.certs(t, "vault2")

	orig := createCert(t, src, "bk", "application/x-pkcs12")

	backup, err := src.BackupCertificate(ctx, "bk", nil)
	if err != nil {
		t.Fatalf("BackupCertificate: %v", err)
	}

	_, err = src.BackupCertificate(ctx, "missing", nil)
	if statusCodeOf(err) != http.StatusNotFound {
		t.Fatalf("backup of a missing certificate: %v, want 404", err)
	}

	params := azcertificates.RestoreCertificateParameters{CertificateBackup: backup.Value}

	_, err = src.RestoreCertificate(ctx, params, nil)
	if statusCodeOf(err) != http.StatusConflict {
		t.Fatalf("restore over a live certificate: %v, want 409", err)
	}

	// Another vault in the same subscription takes the backup with all three objects.
	restored, err := dst.RestoreCertificate(ctx, params, nil)
	if err != nil {
		t.Fatalf("RestoreCertificate into vault2: %v", err)
	}

	if restored.ID.Version() != orig.ID.Version() || string(restored.CER) != string(orig.CER) {
		t.Fatal("restored certificate differs from the original")
	}

	sec, err := env.secrets(t, "vault2").GetSecret(ctx, "bk", orig.ID.Version(), nil)
	if err != nil || sec.Managed == nil || !*sec.Managed {
		t.Fatalf("restored backing secret: %v", err)
	}

	// A soft-deleted name is a conflict until it is purged.
	if _, err = src.DeleteCertificate(ctx, "bk", nil); err != nil {
		t.Fatalf("DeleteCertificate: %v", err)
	}

	_, err = src.RestoreCertificate(ctx, params, nil)
	if statusCodeOf(err) != http.StatusConflict {
		t.Fatalf("restore over a deleted certificate: %v, want 409", err)
	}

	if _, err = src.PurgeDeletedCertificate(ctx, "bk", nil); err != nil {
		t.Fatalf("PurgeDeletedCertificate: %v", err)
	}

	if _, err = src.RestoreCertificate(ctx, params, nil); err != nil {
		t.Fatalf("restore after purge: %v", err)
	}

	_, err = src.RestoreCertificate(ctx, azcertificates.RestoreCertificateParameters{CertificateBackup: []byte("garbage")}, nil)
	if statusCodeOf(err) != http.StatusBadRequest {
		t.Fatalf("restore of a corrupt blob: %v, want 400", err)
	}
}

// TestSecretPatchWithoutVersion covers UpdateSecret with an empty version, the
// form the azurerm provider sends (PATCH /secrets/{name}/ arrives as
// /secrets/{name}).
func TestSecretPatchWithoutVersion(t *testing.T) {
	env := newCertEnv(t)
	ctx := context.Background()
	secrets := env.secrets(t, "default")

	if _, err := secrets.SetSecret(ctx, "app", azsecrets.SetSecretParameters{Value: to.Ptr("v")}, nil); err != nil {
		t.Fatalf("SetSecret: %v", err)
	}

	status, _, raw := certRoundTrip(t, env.ts.Client(), http.MethodPatch,
		env.ts.URL+"/default/secrets/app?api-version=7.4", `{"tags":{"env":"v2"}}`)
	if status != http.StatusOK {
		t.Fatalf("PATCH /secrets/app = %d: %s", status, raw)
	}

	got, err := secrets.GetSecret(ctx, "app", "", nil)
	if err != nil || got.Tags["env"] == nil || *got.Tags["env"] != "v2" {
		t.Fatalf("tags after update = %v (%v)", got.Tags, err)
	}
}

// TestSecretValueOnlyOnGetAndSet checks that only GetSecret and SetSecret
// return the value. Update, delete, recover and restore responses carry
// attributes only, which matters most for a certificate's secret: its value
// is the private key.
func TestSecretValueOnlyOnGetAndSet(t *testing.T) {
	env := newCertEnv(t)
	ctx := context.Background()
	secrets := env.secrets(t, "default")

	createCert(t, env.certs(t, "default"), "leak", "application/x-pkcs12")

	upd, err := secrets.UpdateSecretProperties(ctx, "leak", "", azsecrets.UpdateSecretPropertiesParameters{
		Tags: map[string]*string{"a": to.Ptr("b")},
	}, nil)
	if err != nil || upd.Value != nil {
		t.Fatalf("UpdateSecretProperties value = %v (%v), want none", upd.Value, err)
	}

	set, err := secrets.SetSecret(ctx, "plain", azsecrets.SetSecretParameters{Value: to.Ptr("v")}, nil)
	if err != nil || set.Value == nil || *set.Value != "v" {
		t.Fatalf("SetSecret value = %v (%v)", set.Value, err)
	}

	backup, err := secrets.BackupSecret(ctx, "plain", nil)
	if err != nil {
		t.Fatalf("BackupSecret: %v", err)
	}

	del, err := secrets.DeleteSecret(ctx, "plain", nil)
	if err != nil || del.Value != nil {
		t.Fatalf("DeleteSecret value = %v (%v), want none", del.Value, err)
	}

	gotDel, err := secrets.GetDeletedSecret(ctx, "plain", nil)
	if err != nil || gotDel.Value != nil {
		t.Fatalf("GetDeletedSecret value = %v (%v), want none", gotDel.Value, err)
	}

	rec, err := secrets.RecoverDeletedSecret(ctx, "plain", nil)
	if err != nil || rec.Value != nil {
		t.Fatalf("RecoverDeletedSecret value = %v (%v), want none", rec.Value, err)
	}

	restored, err := env.secrets(t, "vault2").RestoreSecret(ctx, azsecrets.RestoreSecretParameters{SecretBackup: backup.Value}, nil)
	if err != nil || restored.Value != nil {
		t.Fatalf("RestoreSecret value = %v (%v), want none", restored.Value, err)
	}

	// The certificate bundle never carries key material.
	_, _, raw := certRoundTrip(t, env.ts.Client(), http.MethodGet, env.ts.URL+"/default/certificates/leak?api-version=7.4", "")
	if strings.Contains(string(raw), `"value"`) || strings.Contains(string(raw), "PRIVATE") {
		t.Fatalf("certificate bundle leaks the secret: %s", raw)
	}
}

func TestSDKCancelCompletedCertificateOperation(t *testing.T) {
	env := newCertEnv(t)
	ctx := context.Background()
	certs := env.certs(t, "default")

	createCert(t, certs, "op", "application/x-pkcs12")

	op, err := certs.UpdateCertificateOperation(ctx, "op", azcertificates.UpdateCertificateOperationParameter{
		CancellationRequested: to.Ptr(true),
	}, nil)
	if err != nil {
		t.Fatalf("UpdateCertificateOperation: %v", err)
	}

	if op.Status == nil || *op.Status != "completed" || op.CancellationRequested == nil || !*op.CancellationRequested {
		t.Fatalf("operation = status %v cancel %v", op.Status, op.CancellationRequested)
	}

	_, err = certs.UpdateCertificateOperation(ctx, "missing", azcertificates.UpdateCertificateOperationParameter{
		CancellationRequested: to.Ptr(true),
	}, nil)
	if statusCodeOf(err) != http.StatusNotFound {
		t.Fatalf("cancel on a missing certificate: %v, want 404", err)
	}
}

func TestSDKCertificateOwnsItsName(t *testing.T) {
	env := newCertEnv(t)
	ctx := context.Background()
	certs := env.certs(t, "default")
	secrets := env.secrets(t, "default")

	createCert(t, certs, "owned", "application/x-pkcs12")

	_, err := secrets.SetSecret(ctx, "owned", azsecrets.SetSecretParameters{Value: to.Ptr("x")}, nil)
	if statusCodeOf(err) != http.StatusConflict {
		t.Fatalf("SetSecret on a certificate's secret: %v, want 409", err)
	}

	if _, err = secrets.SetSecret(ctx, "plain", azsecrets.SetSecretParameters{Value: to.Ptr("x")}, nil); err != nil {
		t.Fatalf("SetSecret: %v", err)
	}

	_, err = certs.CreateCertificate(ctx, "plain", azcertificates.CreateCertificateParameters{
		CertificatePolicy: selfSignedCertPolicy("application/x-pkcs12"),
	}, nil)
	if statusCodeOf(err) != http.StatusConflict {
		t.Fatalf("certificate over an existing secret: %v, want 409", err)
	}

	// A cancellation request is kept on the operation.
	if _, err = certs.UpdateCertificateOperation(ctx, "owned", azcertificates.UpdateCertificateOperationParameter{
		CancellationRequested: to.Ptr(true),
	}, nil); err != nil {
		t.Fatalf("UpdateCertificateOperation: %v", err)
	}

	op, err := certs.GetCertificateOperation(ctx, "owned", nil)
	if err != nil || op.CancellationRequested == nil || !*op.CancellationRequested {
		t.Fatalf("GetCertificateOperation cancellation = %v (%v), want true", op.CancellationRequested, err)
	}

	if op.IssuerParameters == nil || *op.IssuerParameters.Name != "Self" {
		t.Fatalf("self-signed operation issuer = %+v", op.IssuerParameters)
	}
}

func TestSDKImportedCertificateOperationIssuer(t *testing.T) {
	env := newCertEnv(t)
	ctx := context.Background()
	certs := env.certs(t, "default")

	leafKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}

	_, leaf := issuedChain(t, leafKey)

	pfx, err := pkcs12.LegacyDES.Encode(leafKey, leaf, nil, "")
	if err != nil {
		t.Fatal(err)
	}

	if _, err = certs.ImportCertificate(ctx, "imp", azcertificates.ImportCertificateParameters{
		Base64EncodedCertificate: to.Ptr(base64.StdEncoding.EncodeToString(pfx)),
	}, nil); err != nil {
		t.Fatalf("ImportCertificate: %v", err)
	}

	op, err := certs.GetCertificateOperation(ctx, "imp", nil)
	if err != nil || op.IssuerParameters == nil || *op.IssuerParameters.Name != "Unknown" {
		t.Fatalf("imported operation issuer = %+v (%v), want Unknown", op.IssuerParameters, err)
	}
}
