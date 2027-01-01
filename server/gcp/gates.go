package gcp

import (
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/oauth"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

// cloudName names the cloud in the gates and in callers.
const cloudName = "gcp"

// authBearer is the scheme of every route: a Google OAuth access token.
const authBearer server.AuthScheme = "google-bearer"

// newGates returns GCP's adapters for the stages of the pipeline.
func newGates(d *Drivers, auth *oauth.Authenticator) server.Gates {
	return server.Gates{
		Cloud: cloudName,
		Clock: d.Clock,
		Codec: gcprest.OnePlatform,
		// An opt-in /<api>.googleapis.com/ path alias names the API for paths more
		// than one service serves (see sharedpath). Any other path is untouched.
		Normalizers:    []server.Normalizer{NormalizeAlias, normalizeProjectNumber(d)},
		EnforceAuth:    d.EnforceAuth,
		DefaultAuth:    authBearer,
		Authenticators: map[server.AuthScheme]server.Authenticator{authBearer: newBearerAuthenticator(auth)},
		Admit:          server.NoAdmission{},
		Scope:          newScopeResolver(d),
		Authorize:      server.AuthorizationNotModeled{Deferral: "D1-def-authz"},
		Containers:     newContainerChecker(d),
		Locks:          server.NoLocks{},
		Audit:          newAuditor(d),
	}
}
