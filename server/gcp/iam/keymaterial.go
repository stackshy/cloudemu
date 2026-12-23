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

var _ oauth.Directory = (*Handler)(nil)

// VerificationKeys implements oauth.Directory over the IAM driver, so the
// answer always reflects the persisted keys and the current disabled bits.
func (h *Handler) VerificationKeys(ctx context.Context, email, kid string) ([]*rsa.PublicKey, error) {
	keys, err := h.iam.ListAccessKeys(ctx, email)
	if err != nil {
		return nil, oauth.ErrAccountNotFound
	}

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

		if pub := publicKeyFromPEM(keys[i].SecretAccessKey); pub != nil {
			out = append(out, pub)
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

// publicKeyFromPEM returns the public half of a stored PKCS#8 RSA private key,
// or nil when the secret is not one (a key from before real key material).
func publicKeyFromPEM(secret string) *rsa.PublicKey {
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

	return &priv.PublicKey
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
func (h *Handler) mintKey(ctx context.Context, email, algorithm string) (*iamdriver.AccessKeyInfo, string, error) {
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
	privPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))

	stored := string(pem.EncodeToMemory(&pem.Block{
		Type: "PRIVATE KEY", Headers: map[string]string{keyAlgorithmHeader: algorithm}, Bytes: der,
	}))

	if importErr := importer.ImportAccessKey(ctx, email, keyID, stored); importErr != nil {
		return nil, "", importErr
	}

	keys, err := h.iam.ListAccessKeys(ctx, email)
	if err != nil {
		return nil, "", err
	}

	for i := range keys {
		if keys[i].AccessKeyID == keyID {
			return &keys[i], privPEM, nil
		}
	}

	return nil, "", errKeyVanished
}
