package azure

import (
	"context"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// vaultAudience is the resource of an Entra token for Key Vault.
const vaultAudience = "https://vault.azure.net"

// vaultAuthenticator checks the callers of a vault: they need an Entra token
// for Key Vault.
type vaultAuthenticator struct{ tokens iamdriver.AzureTokens }

// Scope implements server.Authenticator. The SDKs send their first call without
// a token and without its body, and send it whole once a 401 told them where
// to get the token. So that answer is there with authentication off too.
func (vaultAuthenticator) Scope(r *http.Request, _ *server.Call) error {
	if r.Header.Get("Authorization") != "" {
		return nil
	}

	return cerrors.New(cerrors.Unauthenticated, "bearer token required")
}

// Authenticate implements server.Authenticator.
func (a vaultAuthenticator) Authenticate(r *http.Request, c *server.Call) (context.Context, error) {
	if _, ok := bearerToken(r); !ok {
		return nil, cerrors.New(cerrors.Unauthenticated, "bearer token required")
	}

	return bearerAuthenticator{tokens: a.tokens, audiences: []string{vaultAudience}}.Authenticate(r, c)
}
