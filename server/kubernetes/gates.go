package kubernetes

import (
	"context"
	"net/http"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/k8sstatus"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// authBearer is the scheme of every route: a bearer token a cluster accepts.
const authBearer server.AuthScheme = "cluster-bearer"

// newGates returns the adapters of the Kubernetes listener for the stages of
// the pipeline. The data plane checks namespaces and admission itself.
func newGates(g *Gate) server.Gates {
	return server.Gates{
		Cloud:          "kubernetes",
		Clock:          g.api.Clock(),
		Codec:          k8sstatus.Codec{},
		EnforceAuth:    true,
		DefaultAuth:    authBearer,
		Authenticators: map[server.AuthScheme]server.Authenticator{authBearer: g},
		Admit:          server.NoAdmission{},
		Scope:          newScopeResolver(),
		Authorize:      server.AuthorizationNotModeled{Deferral: "D1-def-authz"},
		Containers:     server.NoContainers{},
		Locks:          server.NoLocks{},
		Audit:          server.NoAudit{Deferral: "D1-def-audit"},
	}
}

// scopeResolver records the path a request addresses. The cluster and the
// namespace are parts of it that the data plane reads.
type scopeResolver struct{}

func newScopeResolver() scopeResolver { return scopeResolver{} }

// Resolve implements server.ScopeResolver.
func (scopeResolver) Resolve(r *http.Request, c *server.Call) (context.Context, scope.Request, error) {
	c.Resource = r.URL.Path
	req, _ := scope.FromContext(r.Context())

	return r.Context(), req, nil
}
