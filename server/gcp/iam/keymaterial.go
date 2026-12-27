package iam

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/server/gcp/oauth"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

const (
	rsaKeyBits      = 2048
	rsaSmallKeyBits = 1024
	keyIDBytes      = 20 // 40 hex characters, like a Google key id

	certificatePEMType    = "CERTIFICATE"
	keyOriginUserProvided = "USER_PROVIDED"

	keyTypeUserManaged   = "USER_MANAGED"
	keyTypeSystemManaged = "SYSTEM_MANAGED"

	// keyTypeHeader is the PEM header that marks a Google-managed key. The
	// portable driver has no key type field, and the header is persisted with
	// the key.
	keyTypeHeader = "Key-Type"
	// keyAlgorithmHeader is the PEM header that records the keyAlgorithm a key
	// was requested with. The portable driver has no field for it, and the
	// header is persisted with the key.
	keyAlgorithmHeader = "Key-Algorithm"
)

var (
	errNoKeyImporter = errors.New("the IAM driver cannot store service account key material")
	errKeyVanished   = errors.New("created key not found")
)

// Option configures a Handler.
type Option func(*Handler)

// WithTokenStore gives the handler the store that backs generateAccessToken.
// Without it generateAccessToken answers 501.
func WithTokenStore(s *oauth.Store) Option {
	return func(h *Handler) { h.tokens = s }
}

// WithClock supplies the clock for JWT expiration checks.
func WithClock(c config.Clock) Option {
	return func(h *Handler) {
		if c != nil {
			h.clock = c
		}
	}
}

var _ oauth.Directory = (*Handler)(nil)

// VerificationKeys implements oauth.Directory over the IAM driver, so the
// answer always reflects the persisted keys and the current disabled bits.
func (h *Handler) VerificationKeys(ctx context.Context, email, kid string) ([]*rsa.PublicKey, error) {
	before, err := h.iam.GetUser(ctx, email)
	if err != nil {
		return nil, oauth.ErrAccountNotFound
	}

	keys, err := h.iam.ListAccessKeys(ctx, email)
	if err != nil {
		return nil, oauth.ErrAccountNotFound
	}

	out, err := h.enabledKeys(email, kid, keys)

	// Checked last: if the account was deleted or created since, the keys may be
	// those of the deleted account and its disabled bits are gone.
	if after, lookupErr := h.iam.GetUser(ctx, email); lookupErr != nil || after.ID != before.ID {
		return nil, oauth.ErrAccountNotFound
	}

	return out, err
}

// ValidateScopes implements oauth.Directory. A driver without the GCP
// operations knows no scopes and accepts any.
func (h *Handler) ValidateScopes(scopes string) error {
	if s, ok := h.iam.(iamdriver.GCPExtras); ok {
		return s.ValidateTokenScopes(scopes)
	}

	return nil
}

// enabledKeys returns the public keys among keys that may sign for the account.
func (h *Handler) enabledKeys(email, kid string, keys []iamdriver.AccessKeyInfo) ([]*rsa.PublicKey, error) {
	if h.isDisabled(email) {
		return nil, oauth.ErrAccountDisabled
	}

	var out []*rsa.PublicKey

	for i := range keys {
		if kid != "" && keys[i].AccessKeyID != kid {
			continue
		}

		if h.isKeyDisabled(keys[i].AccessKeyID) {
			if kid != "" {
				return nil, oauth.ErrKeyDisabled
			}

			continue
		}

		if pk, ok := h.toPublishedKey(&keys[i]); ok {
			out = append(out, pk.pub)
		}
	}

	if len(out) == 0 {
		return nil, oauth.ErrKeyNotFound
	}

	return out, nil
}

// isDisabled reports whether the service account is disabled.
func (h *Handler) isDisabled(email string) bool {
	s, ok := h.iam.(iamdriver.GCPExtras)
	return ok && s.UserDisabled(email)
}

// privateKeyFromPEM parses a stored PKCS#8 RSA private key. It returns nil when
// the secret is not one (a key from before real key material).
func privateKeyFromPEM(secret string) *rsa.PrivateKey {
	block, _ := pem.Decode([]byte(secret))
	if block == nil {
		return nil
	}

	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil
	}

	priv, ok := k.(*rsa.PrivateKey)
	if !ok {
		return nil
	}

	return priv
}

// uploadedCertificate parses the certificate stored for an uploaded key. It
// returns nil for a key that Google, or the emulator, created.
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

// rsaKeyAlgorithm is the keyAlgorithm of an uploaded key. Google names only two
// key sizes.
func rsaKeyAlgorithm(cert *x509.Certificate) string {
	pub, ok := cert.PublicKey.(*rsa.PublicKey)
	if !ok {
		return keyAlgUnspecified
	}

	switch pub.N.BitLen() {
	case rsaKeyBits:
		return keyAlgRSA2048
	case rsaSmallKeyBits:
		return keyAlgRSA1024
	default:
		return keyAlgUnspecified
	}
}

// keyTypeOf returns the keyType of a stored key.
func keyTypeOf(secret string) string {
	if block, _ := pem.Decode([]byte(secret)); block != nil && block.Headers[keyTypeHeader] == keyTypeSystemManaged {
		return keyTypeSystemManaged
	}

	return keyTypeUserManaged
}

// keyByID returns the key with that id, or nil.
func keyByID(keys []iamdriver.AccessKeyInfo, keyID string) *iamdriver.AccessKeyInfo {
	for i := range keys {
		if keys[i].AccessKeyID == keyID {
			return &keys[i]
		}
	}

	return nil
}

// keyAlgorithmOf returns the keyAlgorithm a stored key was requested with. Keys
// without the header are KEY_ALG_RSA_2048.
func keyAlgorithmOf(secret string) string {
	if block, _ := pem.Decode([]byte(secret)); block != nil && block.Headers[keyAlgorithmHeader] != "" {
		return block.Headers[keyAlgorithmHeader]
	}

	return keyAlgRSA2048
}

// mintKey generates a 2048-bit RSA key and stores it in the driver as the
// service account's key, labeled with algorithm. It returns the driver record
// and the PEM private key for the client, which carries no headers.
func (h *Handler) mintKey(ctx context.Context, email, algorithm, keyType string) (*iamdriver.AccessKeyInfo, string, error) {
	importer, ok := h.iam.(iamdriver.AccessKeyImporter)
	if !ok {
		return nil, "", errNoKeyImporter
	}

	priv, err := rsa.GenerateKey(rand.Reader, rsaKeyBits)
	if err != nil {
		return nil, "", err
	}

	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return nil, "", err
	}

	idRaw := make([]byte, keyIDBytes)
	if _, err = rand.Read(idRaw); err != nil {
		return nil, "", err
	}

	keyID := hex.EncodeToString(idRaw)
	block := &pem.Block{Type: "PRIVATE KEY", Bytes: der}
	privPEM := string(pem.EncodeToMemory(block))

	stored := string(pem.EncodeToMemory(&pem.Block{
		Type: "PRIVATE KEY", Headers: map[string]string{keyAlgorithmHeader: algorithm, keyTypeHeader: keyType}, Bytes: der,
	}))

	if importErr := importer.ImportAccessKey(ctx, email, keyID, stored); importErr != nil {
		return nil, "", importErr
	}

	keys, err := h.iam.ListAccessKeys(ctx, email)
	if err != nil {
		return nil, "", err
	}

	if k := keyByID(keys, keyID); k != nil {
		return k, privPEM, nil
	}

	return nil, "", errKeyVanished
}
