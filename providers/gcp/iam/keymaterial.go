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
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

const (
	rsaKeyBits    = 2048
	keyIDBytes    = 20 // 40 hex characters, like a Google key id
	pemPrivateKey = "PRIVATE KEY"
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

// StoredServiceAccountKey returns the key keyID of the service account email.
func (m *Mock) StoredServiceAccountKey(ctx context.Context, email, keyID string) (*driver.AccessKeyInfo, error) {
	keys, err := m.ListAccessKeys(ctx, email)
	if err != nil {
		return nil, err
	}

	for i := range keys {
		if keys[i].AccessKeyID == keyID {
			return &keys[i], nil
		}
	}

	return nil, cerrors.New(cerrors.Internal, "created key not found")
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
