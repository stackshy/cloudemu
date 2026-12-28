package azure

import (
	"context"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/authctx"
	"github.com/stackshy/cloudemu/v2/server/wire/azurestorage"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// bearerAuthenticator checks Azure AD bearer tokens.
//
// The provider checks the token through tokens: cloudemu cannot verify a real Azure
// token's signature (it does not hold Azure AD's private key), so it validates
// the token's STRUCTURE and CLAIMS (well-formed three-part JWT, an accepted
// Azure audience, an un-expired "exp" on the provider's clock and a principal
// claim) and NOT the signature. It only reads the Authorization header, so the
// request body is left untouched for the handler.
type bearerAuthenticator struct{ tokens iamdriver.AzureTokens }

func newBearerAuthenticator(tokens iamdriver.AzureTokens) bearerAuthenticator {
	return bearerAuthenticator{tokens: tokens}
}

// Scope implements server.Authenticator: a bearer token carries no limits of
// its own.
func (bearerAuthenticator) Scope(*http.Request, *server.Call) error { return nil }

// Authenticate implements server.Authenticator.
func (a bearerAuthenticator) Authenticate(r *http.Request, _ *server.Call) (context.Context, error) {
	token, ok := bearerToken(r)
	if !ok {
		// Storage tells a request with no credentials from one with a scheme
		// it does not accept.
		reason := ""
		if r.Header.Get("Authorization") == "" {
			reason = azurestorage.ReasonNoCredentials
		}

		return nil, cerrors.NewReason(cerrors.Unauthenticated, reason, "Request is missing a Bearer authentication token")
	}

	p, err := a.tokens.VerifyToken(token, r.Host)
	if err != nil {
		return nil, cerrors.NewReason(cerrors.Unauthenticated, azurestorage.ReasonBadToken, cerrors.Message(err))
	}

	ctx := authctx.WithAzurePrincipal(r.Context(), authctx.AzurePrincipal{ObjectID: p.ObjectID, AppID: p.AppID, TenantID: p.TenantID})

	return authctx.WithCaller(ctx, callerOf(p.ObjectID, p.AppID)), nil
}

// callerOf is the caller behind a token: the signed-in user, or the
// application when the token names only that.
func callerOf(objectID, appID string) authctx.Caller {
	if objectID == "" {
		return authctx.Caller{Cloud: cloudName, Kind: authctx.KindApp, ID: appID, Display: appID}
	}

	return authctx.Caller{Cloud: cloudName, Kind: authctx.KindUser, ID: objectID, Display: objectID}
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
