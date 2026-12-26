package azure

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/authctx"
	"github.com/stackshy/cloudemu/v2/server/wire/azurestorage"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// newAuthGate builds the Azure claims-based authentication pre-dispatch hook.
//
// The provider checks the token through tokens: cloudemu cannot verify a real Azure
// token's signature (it does not hold Azure AD's private key), so it validates
// the token's STRUCTURE and CLAIMS (well-formed three-part JWT, an accepted
// Azure audience, an un-expired "exp" on the provider's clock and a principal
// claim) and NOT the signature. On success the gate attaches the principal to
// the request context; on failure it writes the refusal with the codec of the
// route and stops dispatch. It only
// reads the Authorization header, so the request body is left untouched for
// the downstream handler.
func newAuthGate(tokens iamdriver.AzureTokens, resolve resolver) preDispatch {
	return func(w http.ResponseWriter, r *http.Request) (*http.Request, bool) {
		// The AAD bootstrap routes (metadata discovery, OpenID discovery and the
		// token endpoint) are public even with EnforceAuth on: a caller cannot
		// present a bearer token to the endpoint that issues tokens, and discovery
		// necessarily precedes authentication.
		if _, route, _ := resolve(r); route != nil && route.Public != nil && route.Public(r) {
			return r, true
		}

		token, ok := bearerToken(r)
		if !ok {
			// Storage tells a request with no credentials from one with a scheme
			// it does not accept.
			reason := ""
			if r.Header.Get("Authorization") == "" {
				reason = azurestorage.ReasonNoCredentials
			}

			return refuse(w, r, resolve, cerrors.NewReason(cerrors.Unauthenticated, reason,
				"Request is missing a Bearer authentication token"))
		}

		p, err := tokens.VerifyToken(token, r.Host)
		if err != nil {
			return refuse(w, r, resolve, cerrors.NewReason(cerrors.Unauthenticated, azurestorage.ReasonBadToken, cerrors.Message(err)))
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
