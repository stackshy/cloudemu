package ocm

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"
	"unicode"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/ocm/driver"
)

// tokenLifetime is how long an SSO access token is valid, as on
// sso.redhat.com.
const tokenLifetime = 900 * time.Second

// MintToken returns a new SSO access token, issued now by the provider clock.
// Its id opens the OCM API until the token expires (see VerifyToken).
//
//cloudemu:nointercept the SSO token endpoint of `rosa login`; no OCM operation
func (m *Mock) MintToken() driver.AccessToken {
	now := m.now()
	tok := driver.AccessToken{ID: "cloudemu-ocm-" + rand.Text(), IssuedAt: now, ExpiresAt: now.Add(tokenLifetime)}

	m.mu.Lock()
	defer m.mu.Unlock()

	_, _ = m.tokens.DeleteWhere(func(_ string, old driver.AccessToken) (bool, error) { return !now.Before(old.ExpiresAt), nil })

	m.tokens.Set(tok.ID, tok)

	return tok
}

// VerifyToken reports whether id is the id of an access token MintToken issued
// and that has not expired by the provider clock.
//
//cloudemu:nointercept the gate reads it for every call; no OCM operation
func (m *Mock) VerifyToken(id string) bool {
	tok, ok := m.tokens.Get(id)

	return ok && m.now().Before(tok.ExpiresAt)
}

// SeedOfflineToken makes token an offline token `rosa login` can exchange for
// an access token. On console.redhat.com the user copies one from the page;
// here the seed fixtures name it. Seeding one twice changes nothing.
//
//cloudemu:nointercept a seed fixture; no OCM operation
func (m *Mock) SeedOfflineToken(token string) error {
	if token == "" || strings.ContainsFunc(token, unicode.IsSpace) {
		return cerrors.New(cerrors.InvalidArgument, "an offline token has no spaces and is not empty")
	}

	m.offlineTokens.Set(tokenKey(token), true)

	return nil
}

// VerifyOfflineToken reports whether token is a seeded offline token. They do
// not expire.
//
//cloudemu:nointercept the gate reads it for every login; no OCM operation
func (m *Mock) VerifyOfflineToken(token string) bool { return m.offlineTokens.Has(tokenKey(token)) }

// tokenKey is the key of an offline token: its hash, so a saved state does not
// hold the credential.
func tokenKey(token string) string {
	sum := sha256.Sum256([]byte(token))

	return hex.EncodeToString(sum[:])
}
