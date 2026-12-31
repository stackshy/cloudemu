package iam

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
	"github.com/stackshy/cloudemu/v2/services/iam/driver/gcproles"
)

const (
	uploadedKeyIDBytes = 20 // 40 hex characters, like a Google key id
	certificatePEMType = "CERTIFICATE"
	x509Version3       = 3
)

// UploadAccessKey registers the RSA public key in certificatePEM as a
// user-managed key of the service account. The certificate takes the place of
// the key's secret, so it is kept in snapshots like any other key.
// https://cloud.google.com/iam/docs/keys-upload
func (m *Mock) UploadAccessKey(ctx context.Context, userName string, certificatePEM []byte) (*driver.AccessKeyInfo, error) {
	stored, err := rsaCertificate(certificatePEM)
	if err != nil {
		return nil, err
	}

	raw := make([]byte, uploadedKeyIDBytes)
	if _, err = rand.Read(raw); err != nil {
		return nil, cerrors.Newf(cerrors.Internal, "generate key id: %v", err)
	}

	keyID := hex.EncodeToString(raw)
	if importErr := m.ImportAccessKey(ctx, userName, keyID, stored); importErr != nil {
		return nil, importErr
	}

	ak, ok := m.accessKeys.Get(keyID)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "service account key %q not found", keyID)
	}

	info := toAccessKeyInfo(ak)

	return &info, nil
}

// EnsureSystemManagedKey returns the account's Google-managed key, or stores
// the candidate as that key when it has none. The lookup and the insert share
// the lifecycle lock, so concurrent first signatures agree on one key. The
// caller makes the candidate outside the lock, since key generation is slow.
func (m *Mock) EnsureSystemManagedKey(_ context.Context, userName, accessKeyID, secretAccessKey string) (*driver.AccessKeyInfo, error) {
	if accessKeyID == "" || !strings.Contains(secretAccessKey, systemKeyMarker) {
		return nil, cerrors.New(cerrors.InvalidArgument, "a Google-managed key needs an id and system-managed key material")
	}

	m.life.Lock()
	defer m.life.Unlock()

	if !m.users.Has(userName) {
		return nil, cerrors.Newf(cerrors.NotFound, "service account %q not found", userName)
	}

	for _, ak := range m.accessKeys.SortedValues() {
		if ak.UserName == userName && strings.Contains(ak.SecretAccessKey, systemKeyMarker) {
			info := toAccessKeyInfo(ak)
			return &info, nil
		}
	}

	ak := &accessKeyData{
		AccessKeyID:     accessKeyID,
		SecretAccessKey: secretAccessKey,
		UserName:        userName,
		Status:          keyStatusActive,
		CreatedAt:       m.opts.Clock.Now().UTC().Format(timeFormat),
	}

	if !m.accessKeys.SetIfAbsent(accessKeyID, ak) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "access key %q already exists", accessKeyID)
	}

	info := toAccessKeyInfo(ak)

	return &info, nil
}

// rsaCertificate checks that data is a PEM X.509 v3 certificate of an RSA key
// and returns it without PEM headers or surrounding text.
func rsaCertificate(data []byte) (string, error) {
	block, _ := pem.Decode(data)
	if block == nil || block.Type != certificatePEMType {
		return "", errPublicKeyData()
	}

	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil || cert.Version != x509Version3 {
		return "", errPublicKeyData()
	}

	if _, ok := cert.PublicKey.(*rsa.PublicKey); !ok {
		return "", errPublicKeyData()
	}

	return string(pem.EncodeToMemory(&pem.Block{Type: certificatePEMType, Bytes: block.Bytes})), nil
}

// uploadedCertificate parses the certificate stored for an uploaded key. It
// returns nil for a key that was not uploaded as a certificate.
func uploadedCertificate(secret string) *x509.Certificate {
	block, _ := pem.Decode([]byte(secret))
	if block == nil || block.Type != certificatePEMType {
		return nil
	}

	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil
	}

	return cert
}

// certificateExpired reports whether secret is an uploaded certificate outside
// its validity period at now.
func certificateExpired(secret string, now time.Time) bool {
	cert := uploadedCertificate(secret)
	return cert != nil && (now.Before(cert.NotBefore) || now.After(cert.NotAfter))
}

func errPublicKeyData() error {
	return cerrors.New(cerrors.InvalidArgument,
		"Invalid value for publicKeyData: it must be an RSA public key that is wrapped in a PEM-encoded X.509 v3 certificate.")
}

// ValidateTokenScopes checks the space-separated scopes of an access token
// request. At least one is required and every one must exist. The message is
// the one Google's token endpoint sends.
// https://developers.google.com/identity/protocols/oauth2/service-account#error-codes
func (*Mock) ValidateTokenScopes(scopes string) error {
	requested := strings.Fields(scopes)

	valid := len(requested) > 0
	for _, s := range requested {
		valid = valid && gcproles.ValidScope(s)
	}

	if !valid {
		return cerrors.New(cerrors.InvalidArgument, "Invalid OAuth scope or ID token audience provided.")
	}

	return nil
}
