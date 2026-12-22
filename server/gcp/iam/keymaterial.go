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
	rsaKeyBits = 2048
	keyIDBytes = 20 // 40 hex characters, like a Google key id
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

// WithClock sets the clock that ages soft-deleted accounts and roles, so a
// FakeClock makes the retention windows deterministic.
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

// isDisabled reports whether the service account carries the disabled bit.
func (h *Handler) isDisabled(email string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()

	return h.disabled[email]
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

// mintKey generates an RSA key and stores it in the driver as the service
// account's key, returning the driver record and the PEM private key.
func (h *Handler) mintKey(ctx context.Context, email string) (*iamdriver.AccessKeyInfo, string, error) {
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

	if importErr := importer.ImportAccessKey(ctx, email, keyID, privPEM); importErr != nil {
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
