package openshift

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/authctx"
	"github.com/stackshy/cloudemu/v2/server/wire/oauth2"
	ocmdriver "github.com/stackshy/cloudemu/v2/services/ocm/driver"
)

// authBearer is the scheme of the API: an SSO access token.
const authBearer server.AuthScheme = "ocm-bearer"

// maxFormBytes bounds the body of a token request, a few hundred bytes of form.
const maxFormBytes = 64 << 10

// isAdmin reports whether token is the admin token.
func isAdmin(adminToken, token string) bool {
	return adminToken != "" && subtle.ConstantTimeCompare([]byte(token), []byte(adminToken)) == 1
}

// callerContext returns the context of r with the one caller OCM knows here.
func callerContext(r *http.Request) context.Context {
	return authctx.WithCaller(r.Context(), authctx.Caller{Cloud: cloudName, Kind: authctx.KindUser})
}

// bearerAuthenticator checks the callers of the OCM API: the admin token, or an
// access token the token endpoint issued.
type bearerAuthenticator struct {
	tokens     ocmdriver.OCM
	adminToken string
}

func newBearerAuthenticator(tokens ocmdriver.OCM, adminToken string) bearerAuthenticator {
	return bearerAuthenticator{tokens: tokens, adminToken: adminToken}
}

// Scope implements server.Authenticator: an access token carries no limits the
// emulator checks.
func (bearerAuthenticator) Scope(*http.Request, *server.Call) error { return nil }

// Authenticate implements server.Authenticator.
func (a bearerAuthenticator) Authenticate(r *http.Request, _ *server.Call) (context.Context, error) {
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if token = strings.TrimSpace(token); !strings.EqualFold(scheme, "bearer") || token == "" {
		return nil, cerrors.New(cerrors.Unauthenticated, "Request doesn't contain the 'Authorization' header or the 'cs_jwt' cookie")
	}

	if !isAdmin(a.adminToken, token) && !a.tokens.VerifyToken(tokenID(token)) {
		return nil, cerrors.New(cerrors.Unauthenticated, "Bearer token is not valid or has expired")
	}

	return callerContext(r), nil
}

// jwtParts are the header, the payload and the signature of a JWT.
const jwtParts = 3

// tokenID returns the jti claim of a JWT, or "". The tokens are not signed: the
// id is a random secret only the token holds, and the provider knows the ones it
// issued.
func tokenID(token string) string {
	parts := strings.Split(token, ".")
	if len(parts) != jwtParts {
		return ""
	}

	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}

	var claims struct {
		ID string `json:"jti"`
	}

	if json.Unmarshal(payload, &claims) != nil {
		return ""
	}

	return claims.ID
}

// offlineAuthenticator checks the callers of the token endpoint: they present
// the admin token or a seeded offline token.
type offlineAuthenticator struct {
	tokens     ocmdriver.OCM
	adminToken string
}

func newOfflineAuthenticator(tokens ocmdriver.OCM, adminToken string) offlineAuthenticator {
	return offlineAuthenticator{tokens: tokens, adminToken: adminToken}
}

// Scope implements server.Authenticator.
func (offlineAuthenticator) Scope(*http.Request, *server.Call) error { return nil }

// Authenticate implements server.Authenticator. rosa sends an offline token as
// the refresh_token of a refresh grant, and a service account as the client
// secret of a client credentials grant, in the form or as Basic credentials.
func (a offlineAuthenticator) Authenticate(r *http.Request, _ *server.Call) (context.Context, error) {
	r.Body = http.MaxBytesReader(nil, r.Body, maxFormBytes)
	if err := r.ParseForm(); err != nil {
		return nil, cerrors.New(cerrors.InvalidArgument, "malformed or oversized token request body")
	}

	if token := r.PostForm.Get("refresh_token"); token != "" {
		if !a.accepts(token) {
			return nil, cerrors.NewReason(cerrors.Unauthenticated, oauth2.InvalidGrant, "Invalid refresh token")
		}

		return callerContext(r), nil
	}

	secret := r.PostForm.Get("client_secret")
	if _, password, ok := r.BasicAuth(); ok {
		secret = password
	}

	if !a.accepts(secret) {
		return nil, cerrors.NewReason(cerrors.Unauthenticated, oauth2.UnauthorizedClient, "Invalid client or Invalid client credentials")
	}

	return callerContext(r), nil
}

func (a offlineAuthenticator) accepts(token string) bool {
	return isAdmin(a.adminToken, token) || (token != "" && a.tokens.VerifyOfflineToken(token))
}
