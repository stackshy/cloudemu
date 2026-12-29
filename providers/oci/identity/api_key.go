package identity

import (
	"context"
	"crypto/md5" //nolint:gosec // the OCI key fingerprint format, not a security hash
	"crypto/rsa"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/ocierr"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

const (
	// minAPIKeyBits is the smallest RSA key OCI takes as an API signing key.
	minAPIKeyBits = 2048
	// pemPublicKey is the PEM type of a PKIX public key.
	pemPublicKey = "PUBLIC KEY"
)

// Mock holds the users' API signing keys.
var _ driver.OCIAPIKeys = (*Mock)(nil)

// apiKey is a user's API signing key: the public half of the RSA key pair a
// client signs OCI requests with.
type apiKey struct {
	KeyID          string
	Fingerprint    string
	KeyValue       string
	UserID         string
	TimeCreated    string
	LifecycleState string
}

// apiKeyStoreKey keys a user's API key by user OCID and fingerprint.
func apiKeyStoreKey(userID, fingerprint string) string { return userID + "/" + fingerprint }

// UploadAPIKey adds the PEM public key keyPEM to user userID and returns it
// with its fingerprint.
func (m *Mock) UploadAPIKey(_ context.Context, userID, keyPEM string) (*driver.APIKeyInfo, error) {
	if err := ocierr.Required("key", keyPEM); err != nil {
		return nil, err
	}

	pub, err := parseAPIPublicKey(keyPEM)
	if err != nil {
		return nil, err
	}

	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "the key is not a valid RSA public key: %v", err)
	}

	fp := fingerprint(der)

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.users.Get(userID); !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "user %q not found", userID)
	}

	key := apiKeyStoreKey(userID, fp)
	if _, exists := m.apiKeys.Get(key); exists {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "user %q already has an API key with fingerprint %s", userID, fp)
	}

	k := &apiKey{
		KeyID:          m.opts.TenancyOCID + "/" + userID + "/" + fp,
		Fingerprint:    fp,
		KeyValue:       string(pem.EncodeToMemory(&pem.Block{Type: pemPublicKey, Bytes: der})),
		UserID:         userID,
		TimeCreated:    m.now(),
		LifecycleState: lifecycleActive,
	}

	m.apiKeys.Set(key, k)

	return toAPIKeyInfo(k), nil
}

// ListAPIKeys returns the API keys of user userID.
func (m *Mock) ListAPIKeys(_ context.Context, userID string) ([]driver.APIKeyInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if _, ok := m.users.Get(userID); !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "user %q not found", userID)
	}

	var out []driver.APIKeyInfo

	for _, k := range m.apiKeys.SortedValues() {
		if k.UserID == userID {
			out = append(out, *toAPIKeyInfo(k))
		}
	}

	return out, nil
}

// DeleteAPIKey removes the API key with fingerprint fp from user userID.
func (m *Mock) DeleteAPIKey(_ context.Context, userID, fp string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.apiKeys.Delete(apiKeyStoreKey(userID, fp)) {
		return cerrors.Newf(cerrors.NotFound, "API key %s of user %q not found", fp, userID)
	}

	return nil
}

// SigningKey returns the RSA public key of the API key a request signature's
// keyId names ("<tenancy OCID>/<user OCID>/<fingerprint>"), or false when the
// tenancy is not this one or no user holds that key.
//
//cloudemu:nointercept the auth gate's lookup before the intercepted call; no OCI operation
func (m *Mock) SigningKey(_ context.Context, keyID string) (*rsa.PublicKey, bool) {
	parts := strings.Split(keyID, "/")
	if len(parts) != 3 || parts[0] != m.opts.TenancyOCID {
		return nil, false
	}

	m.mu.RLock()
	k, ok := m.apiKeys.Get(apiKeyStoreKey(parts[1], parts[2]))
	m.mu.RUnlock()

	if !ok || k.LifecycleState != lifecycleActive {
		return nil, false
	}

	pub, err := parseAPIPublicKey(k.KeyValue)

	return pub, err == nil
}

// dropAPIKeys deletes every API key of user userID. Callers hold m.mu.
func (m *Mock) dropAPIKeys(userID string) {
	for key, k := range m.apiKeys.All() {
		if k.UserID == userID {
			m.apiKeys.Delete(key)
		}
	}
}

// parseAPIPublicKey reads a PEM RSA public key (PKIX "PUBLIC KEY" or PKCS #1
// "RSA PUBLIC KEY") of at least 2048 bits.
func parseAPIPublicKey(keyPEM string) (*rsa.PublicKey, error) {
	block, _ := pem.Decode([]byte(strings.TrimSpace(keyPEM)))
	if block == nil {
		return nil, cerrors.New(cerrors.InvalidArgument, "the key is not a PEM public key")
	}

	var (
		pub *rsa.PublicKey
		err error
	)

	switch block.Type {
	case pemPublicKey:
		var parsed any

		parsed, err = x509.ParsePKIXPublicKey(block.Bytes)
		if err == nil {
			var ok bool
			if pub, ok = parsed.(*rsa.PublicKey); !ok {
				return nil, cerrors.New(cerrors.InvalidArgument, "the key is not an RSA public key")
			}
		}
	case "RSA PUBLIC KEY":
		pub, err = x509.ParsePKCS1PublicKey(block.Bytes)
	default:
		return nil, cerrors.Newf(cerrors.InvalidArgument, "the key is a %s, not a public key", block.Type)
	}

	if err != nil {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "the key is not a valid RSA public key: %v", err)
	}

	if pub.N.BitLen() < minAPIKeyBits {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "the key has %d bits; API keys need at least %d", pub.N.BitLen(), minAPIKeyBits)
	}

	return pub, nil
}

// fingerprint is OCI's key fingerprint: the MD5 of the DER public key as
// colon-separated hex, what `openssl md5 -c` prints.
func fingerprint(der []byte) string {
	sum := md5.Sum(der) //nolint:gosec // the OCI fingerprint format, not a security hash

	parts := make([]string, len(sum))
	for i, b := range sum {
		parts[i] = hex.EncodeToString([]byte{b})
	}

	return strings.Join(parts, ":")
}

func toAPIKeyInfo(k *apiKey) *driver.APIKeyInfo {
	return &driver.APIKeyInfo{
		KeyID: k.KeyID, Fingerprint: k.Fingerprint, KeyValue: k.KeyValue, UserID: k.UserID,
		TimeCreated: k.TimeCreated, LifecycleState: k.LifecycleState,
	}
}
