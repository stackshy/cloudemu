package iam

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/gcp/iam/catalog"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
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
		valid = valid && catalog.ValidScope(s)
	}

	if !valid {
		return cerrors.New(cerrors.InvalidArgument, "Invalid OAuth scope or ID token audience provided.")
	}

	return nil
}
