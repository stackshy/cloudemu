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

	keyTypeUserManaged   = "USER_MANAGED"
	keyTypeSystemManaged = "SYSTEM_MANAGED"

	// keyTypeHeader is the PEM header that marks a Google-managed key. The
	// portable driver has no key type field, and the header is persisted with
	// the key.
	keyTypeHeader = "Key-Type"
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
	before, creating := h.createState(email)
	if creating {
		return nil, oauth.ErrAccountNotFound
	}

	keys, err := h.iam.ListAccessKeys(ctx, email)
	if err != nil {
		return nil, oauth.ErrAccountNotFound
	}

	out, err := h.enabledKeys(email, kid, keys)

	// Checked last: if the account was deleted or created since, the keys may be
	// those of the deleted account and its disabled bits are gone.
	if after, creating := h.createState(email); creating || after != before {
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

// createState returns how often the account was created or deleted and whether
// a create is unfinished, so credentials of a deleted account with the same
// email may still exist.
func (h *Handler) createState(email string) (replaced uint64, creating bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	return h.replaced[email], h.creating[email]
}

// closeSignIn refuses sign-in as the account until openSignIn. It reports
// whether sign-in was open before.
func (h *Handler) closeSignIn(email string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()

	wasOpen := !h.creating[email]
	h.replaced[email]++
	h.creating[email] = true

	return wasOpen
}

func (h *Handler) openSignIn(email string) {
	h.mu.Lock()
	defer h.mu.Unlock()

	delete(h.creating, email)
}

// isDisabled reports whether the service account carries the disabled bit.
func (h *Handler) isDisabled(email string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()

	return h.disabled[email]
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

// mintKey generates an RSA key and stores it in the driver as a key of the
// service account, returning the driver record and the PEM private key.
func (h *Handler) mintKey(ctx context.Context, email, keyType string) (*iamdriver.AccessKeyInfo, string, error) {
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

	if keyType == keyTypeSystemManaged {
		block.Headers = map[string]string{keyTypeHeader: keyTypeSystemManaged}
	}

	privPEM := string(pem.EncodeToMemory(block))

	if importErr := importer.ImportAccessKey(ctx, email, keyID, privPEM); importErr != nil {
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
