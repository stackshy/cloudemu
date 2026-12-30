// Package openshift is the server of the Red Hat OpenShift Cluster Manager
// (OCM) API that the rosa CLI drives. It has gates of its own: OCM takes Red
// Hat SSO tokens, not the signatures of the AWS port it is mounted on.
package openshift

import (
	"context"
	"net/http"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/openshift/ocm"
	"github.com/stackshy/cloudemu/v2/server/wire/ocmrest"
	ocmdriver "github.com/stackshy/cloudemu/v2/services/ocm/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// cloudName names the cloud in the gates and in callers.
const cloudName = "openshift"

// Access says who may call the server.
type Access struct {
	// EnforceAuth turns the Authenticate step on.
	EnforceAuth bool
	// AdminToken is a token both the API and the token endpoint take. It may
	// be empty.
	AdminToken string
}

// NewServer returns the OCM server over be, with its own gates. clock is the
// clock of the provider behind be.
func NewServer(be ocmdriver.OCM, clock config.Clock, a Access) *server.Server {
	return server.MustNew(newGates(be, clock, a), ocm.New(be))
}

// Mounted returns the handler that puts s on the port of a cloud's server.
func Mounted(s *server.Server) server.Handler {
	return server.Mounted("ocm", ocmrest.OCM, s, ocm.Paths()...)
}

func newGates(be ocmdriver.OCM, clock config.Clock, a Access) server.Gates {
	return server.Gates{
		Cloud:       cloudName,
		Clock:       clock,
		Codec:       ocmrest.OCM,
		EnforceAuth: a.EnforceAuth,
		DefaultAuth: authBearer,
		Authenticators: map[server.AuthScheme]server.Authenticator{
			authBearer:      newBearerAuthenticator(be, a.AdminToken),
			ocm.AuthOffline: newOfflineAuthenticator(be, a.AdminToken),
		},
		Admit:      server.NoAdmission{},
		Scope:      newScopeResolver(),
		Authorize:  server.AuthorizationNotModeled{Deferral: "D1-def-authz"},
		Containers: server.NoContainers{},
		Locks:      server.NoLocks{},
		Audit:      server.NoAudit{Deferral: "D1-def-audit"},
	}
}

// scopeResolver records the path a request addresses. A ROSA cluster names its
// region in its body, and OCM has one organization here.
type scopeResolver struct{}

func newScopeResolver() scopeResolver { return scopeResolver{} }

// Resolve implements server.ScopeResolver.
func (scopeResolver) Resolve(r *http.Request, c *server.Call) (context.Context, scope.Request, error) {
	c.Resource = r.URL.Path
	req, _ := scope.FromContext(r.Context())

	return r.Context(), req, nil
}
