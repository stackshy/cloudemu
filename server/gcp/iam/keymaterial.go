package iam

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"

	"github.com/stackshy/cloudemu/v2/server/gcp/oauth"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

const (
	rsaKeyBits = 2048
	keyIDBytes = 20 // 40 hex characters, like a Google key id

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

	pemPrivateKey = "PRIVATE KEY"
)

var (
	errNoKeyImporter = errors.New("the IAM driver cannot store service account key material")
	errKeyVanished   = errors.New("created key not found")
)

// Option configures a Handler.
type Option func(*Handler)

// WithAccessTokens gives the handler the driver that backs
// generateAccessToken. Without it generateAccessToken answers 501.
func WithAccessTokens(d iamdriver.AccessTokens) Option {
	return func(h *Handler) { h.tokens = d }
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

		if priv := privateKeyFromPEM(keys[i].SecretAccessKey); priv != nil {
			out = append(out, &priv.PublicKey)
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
	priv, err := parsePrivateKey(secret)
	if err != nil {
		return nil
	}

	return priv
}

// parsePrivateKey decodes a stored key. The key of another algorithm is nil.
func parsePrivateKey(secret string) (*rsa.PrivateKey, error) {
	var der []byte
	if block, _ := pem.Decode([]byte(secret)); block != nil {
		der = block.Bytes
	}

	k, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, err
	}

	priv, _ := k.(*rsa.PrivateKey)

	return priv, nil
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

	keyID, privPEM, stored, err := newKeyMaterial(algorithm, keyType)
	if err != nil {
		return nil, "", err
	}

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

// newKeyMaterial makes an RSA key: its id, its PKCS#8 PEM, and the PEM stored
// in the driver, which also records the algorithm and key type.
func newKeyMaterial(algorithm, keyType string) (keyID, privPEM, stored string, err error) {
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
		Type: pemPrivateKey, Headers: map[string]string{keyAlgorithmHeader: algorithm, keyTypeHeader: keyType}, Bytes: der,
	}))

	return hex.EncodeToString(idRaw), privPEM, stored, nil
}
