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
	rsaKeyBits         = 2048
	rsaSmallKeyBits    = 1024
	keyIDBytes         = 20 // 40 hex characters, like a Google key id
	pemPrivateKey      = "PRIVATE KEY"
	certificatePEMType = "CERTIFICATE"
	x509Version3       = 3

	keyOriginUserProvided = "USER_PROVIDED"
	keyAlgUnspecified     = "KEY_ALG_UNSPECIFIED"
)

var _ driver.GCPKeyMaker = (*Mock)(nil)

// NewServiceAccountKeyMaterial makes a 2048-bit RSA key. Its stored form records
// algorithm and keyType in PEM headers.
//
//cloudemu:nointercept makes key material without reading or changing state
func (*Mock) NewServiceAccountKeyMaterial(algorithm, keyType string) (keyID, privPEM, stored string, err error) {
	priv, err := rsa.GenerateKey(rand.Reader, rsaKeyBits)
	if err != nil {
		return "", "", "", err
	}

	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return "", "", "", err
	}

	idRaw := make([]byte, keyIDBytes)
	if _, err = rand.Read(idRaw); err != nil {
		return "", "", "", err
	}

	privPEM = string(pem.EncodeToMemory(&pem.Block{Type: pemPrivateKey, Bytes: der}))
	stored = string(pem.EncodeToMemory(&pem.Block{
		Type:    pemPrivateKey,
		Headers: map[string]string{driver.GCPKeyAlgorithmHeader: algorithm, driver.GCPKeyTypeHeader: keyType},
		Bytes:   der,
	}))

	return hex.EncodeToString(idRaw), privPEM, stored, nil
}

// CreatedServiceAccountKey returns the key keyID of keys.
//
//cloudemu:nointercept reads no state; ImportAccessKey and ListAccessKeys are wrapped
func (*Mock) CreatedServiceAccountKey(keys []driver.AccessKeyInfo, keyID string) (*driver.AccessKeyInfo, error) {
	for i := range keys {
		if keys[i].AccessKeyID == keyID {
			return &keys[i], nil
		}
	}

	return nil, cerrors.New(cerrors.Internal, "created key not found")
}

// UploadAccessKey registers the RSA public key in certificatePEM as a
// user-managed key of the service account. The certificate takes the place of
// the key's secret, so it is kept in snapshots like any other key. Its stored
// form records the algorithm and key type like a key made here.
// https://cloud.google.com/iam/docs/keys-upload
func (m *Mock) UploadAccessKey(ctx context.Context, userName string, certificatePEM []byte) (*driver.UploadedKey, error) {
	cert, err := rsaCertificate(certificatePEM)
	if err != nil {
		return nil, err
	}

	raw := make([]byte, keyIDBytes)
	if _, err = rand.Read(raw); err != nil {
		return nil, cerrors.Newf(cerrors.Internal, "generate key id: %v", err)
	}

	keyID := hex.EncodeToString(raw)
	algorithm := rsaKeyAlgorithm(cert)
	stored := string(pem.EncodeToMemory(&pem.Block{
		Type:    certificatePEMType,
		Headers: map[string]string{driver.GCPKeyAlgorithmHeader: algorithm, driver.GCPKeyTypeHeader: driver.GCPKeyUserManaged},
		Bytes:   cert.Raw,
	}))

	if importErr := m.ImportAccessKey(ctx, userName, keyID, stored); importErr != nil {
		return nil, importErr
	}

	ak, ok := m.accessKeys.Get(keyID)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "service account key %q not found", keyID)
	}

	return &driver.UploadedKey{
		AccessKeyInfo:   toAccessKeyInfo(ak),
		KeyType:         driver.GCPKeyUserManaged,
		KeyOrigin:       keyOriginUserProvided,
		KeyAlgorithm:    algorithm,
		ValidAfterTime:  cert.NotBefore.UTC().Format(timeFormat),
		ValidBeforeTime: cert.NotAfter.UTC().Format(timeFormat),
	}, nil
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
// and returns it, without the PEM headers or surrounding text of data.
func rsaCertificate(data []byte) (*x509.Certificate, error) {
	block, _ := pem.Decode(data)
	if block == nil || block.Type != certificatePEMType {
		return nil, errPublicKeyData()
	}

	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil || cert.Version != x509Version3 {
		return nil, errPublicKeyData()
	}

	if _, ok := cert.PublicKey.(*rsa.PublicKey); !ok {
		return nil, errPublicKeyData()
	}

	return cert, nil
}

// rsaKeyAlgorithm returns the GCP keyAlgorithm for an uploaded RSA certificate.
func rsaKeyAlgorithm(cert *x509.Certificate) string {
	pub, ok := cert.PublicKey.(*rsa.PublicKey)
	if !ok {
		return keyAlgUnspecified
	}

	switch pub.N.BitLen() {
	case rsaKeyBits:
		return driver.GCPKeyAlgRSA2048
	case rsaSmallKeyBits:
		return driver.GCPKeyAlgRSA1024
	default:
		return keyAlgUnspecified
	}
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

// ValidateTokenRequest checks an access token request of the token endpoint.
// target_audience asks for an ID token, which is not issued here. Otherwise at
// least one of the space-separated scopes is required and every one must
// exist, with the message Google's token endpoint sends.
// https://developers.google.com/identity/protocols/oauth2/service-account#error-codes
func (*Mock) ValidateTokenRequest(_ context.Context, scopes, targetAudience string) error {
	if targetAudience != "" {
		return cerrors.NewReason(cerrors.Unimplemented, driver.ReasonInvalidRequest, "cloudemu does not issue ID tokens.")
	}

	if err := validateScopes(strings.Fields(scopes)); err != nil {
		return cerrors.NewReason(cerrors.InvalidArgument, driver.ReasonInvalidScope, cerrors.Message(err))
	}

	return nil
}

func validateScopes(scopes []string) error {
	valid := len(scopes) > 0
	for _, s := range scopes {
		valid = valid && gcproles.ValidScope(s)
	}

	if !valid {
		return cerrors.New(cerrors.InvalidArgument, "Invalid OAuth scope or ID token audience provided.")
	}

	return nil
}
