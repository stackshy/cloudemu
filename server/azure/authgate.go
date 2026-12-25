package azure

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/authctx"
	"github.com/stackshy/cloudemu/v2/server/azure/aad"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// invalidTokenCode is the error code Azure AD returns for a missing, malformed,
// expired or wrong-audience bearer token.
const invalidTokenCode = "InvalidAuthenticationToken"

// bearerChallengeHeader is the WWW-Authenticate challenge sent with a 401 so an
// Azure SDK knows to acquire a token and retry, mirroring real Azure AD.
const bearerChallengeHeader = `Bearer authorization_uri="https://login.microsoftonline.com/common"`

// newAuthGate builds the Azure claims-based authentication pre-dispatch hook.
//
// The provider checks the token through tokens: cloudemu cannot verify a real Azure
// token's signature (it does not hold Azure AD's private key), so it validates
// the token's STRUCTURE and CLAIMS (well-formed three-part JWT, an accepted
// Azure audience, an un-expired "exp" on the provider's clock and a principal
// claim) and NOT the signature. On success the gate attaches the principal to
// the request context; on failure it writes a 401 and stops dispatch. It only
// reads the Authorization header, so the request body is left untouched for
// the downstream handler.
func newAuthGate(tokens iamdriver.AzureTokens) func(http.ResponseWriter, *http.Request) (*http.Request, bool) {
	return func(w http.ResponseWriter, r *http.Request) (*http.Request, bool) {
		// The AAD bootstrap endpoints (metadata discovery, OpenID discovery and the
		// token endpoint) must be reachable unauthenticated even with EnforceAuth
		// on: a caller cannot present a bearer token to the endpoint that issues
		// tokens, and discovery necessarily precedes authentication. Only requests
		// those handlers serve are exempt (method and path), so nothing else on
		// these paths reaches the blob fallback without a token.
		if aad.IsBootstrapRequest(r) {
			return r, true
		}

		token, ok := bearerToken(r)
		if !ok {
			writeAuthError(w, "Request is missing a Bearer authentication token")
			return r, false
		}

		p, err := tokens.VerifyToken(token, r.Host)
		if err != nil {
			writeAuthError(w, cerrors.Message(err))
			return r, false
		}

		principal := authctx.AzurePrincipal{ObjectID: p.ObjectID, AppID: p.AppID, TenantID: p.TenantID}

		return r.WithContext(authctx.WithAzurePrincipal(r.Context(), principal)), true
	}
}

// bearerToken returns the token from an "Authorization: Bearer <jwt>" header.
// The scheme match is case-insensitive; ok is false when the header is absent or
// carries a different scheme.
func bearerToken(r *http.Request) (string, bool) {
	const prefix = "bearer "

	h := r.Header.Get("Authorization")
	if len(h) < len(prefix) || !strings.EqualFold(h[:len(prefix)], prefix) {
		return "", false
	}

	token := strings.TrimSpace(h[len(prefix):])
	if token == "" {
		return "", false
	}

	return token, true
}

// writeAuthError renders a 401 in the ARM error envelope with the bearer
// challenge header, matching Azure AD's InvalidAuthenticationToken response.
func writeAuthError(w http.ResponseWriter, message string) {
	w.Header().Set("WWW-Authenticate", bearerChallengeHeader)
	azurearm.WriteError(w, http.StatusUnauthorized, invalidTokenCode, message)
}
