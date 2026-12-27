package ecr

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
)

// authTokenTTL is how long a GetAuthorizationToken response stays valid. Real
// ECR tokens last 12 hours.
const authTokenTTL = 12 * time.Hour

var _ driver.RegistryCredentials = (*Mock)(nil)

// registryToken is an issued authorization token. The registry keeps the hash of
// its password only.
type registryToken struct {
	Holder    driver.TokenHolder `json:"holder"`
	ExpiresAt time.Time          `json:"expiresAt"`
}

// GetAuthorizationToken issues the password `docker login`, push and pull need.
func (m *Mock) GetAuthorizationToken(_ context.Context, holder *driver.TokenHolder) (*driver.AuthorizationToken, error) {
	password, err := idgen.SessionToken()
	if err != nil {
		return nil, err
	}

	now := m.opts.Clock.Now().UTC()
	expires := now.Add(authTokenTTL)

	m.dropExpiredTokens(now)
	m.tokens.Set(tokenKey(password), registryToken{Holder: *holder, ExpiresAt: expires})

	return &driver.AuthorizationToken{
		Password:      password,
		ProxyEndpoint: fmt.Sprintf("https://%s.dkr.ecr.%s.amazonaws.com", m.opts.AccountID, m.opts.Region),
		ExpiresAt:     expires,
	}, nil
}

// AuthenticateToken implements driver.RegistryCredentials.
//
//cloudemu:nointercept the auth gate's check before the intercepted call; no AWS operation
func (m *Mock) AuthenticateToken(_ context.Context, password string) (driver.TokenHolder, error) {
	t, ok := m.tokens.Get(tokenKey(password))
	if !ok {
		return driver.TokenHolder{}, errors.New(errors.NotFound, "the registry did not issue this token")
	}

	if !m.opts.Clock.Now().Before(t.ExpiresAt) {
		//nolint:revive // exact ECR message, surfaced verbatim to docker
		return driver.TokenHolder{}, errors.New(errors.FailedPrecondition,
			"Your authorization token has expired. Reauthenticate and try again.")
	}

	return t.Holder, nil
}

func (m *Mock) dropExpiredTokens(now time.Time) {
	for key, t := range m.tokens.All() {
		if !now.Before(t.ExpiresAt) {
			m.tokens.Delete(key)
		}
	}
}

func tokenKey(password string) string {
	sum := sha256.Sum256([]byte(password))

	return hex.EncodeToString(sum[:])
}
