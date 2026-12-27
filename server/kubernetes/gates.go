package kubernetes

import (
	"context"
	"net/http"

	k8s "github.com/stackshy/cloudemu/v2/providers/kubernetes"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/k8sstatus"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// authBearer is the scheme of every route: a bearer token a cluster accepts.
const authBearer server.AuthScheme = "cluster-bearer"

// Access says who may call the clusters of a data plane.
type Access struct {
	// EnforceAuth turns the Authenticate step on.
	EnforceAuth bool
	// AdminToken is a bearer token every cluster takes. It may be empty.
	AdminToken string
	// Verifiers holds the clouds' adapters. It may be nil.
	Verifiers *Verifiers
}

// NewServer returns the Kubernetes server of one data plane, with its own
// gates. The Kubernetes listener serves it, and Mounted puts the same one on
// the port of every cloud, so a cluster takes the same credentials on all.
func NewServer(api API, a Access) *server.Server {
	return server.MustNew(newGates(api, a), New(api))
}

// Mounted returns the handler that puts the data plane under /k8s/ of a cloud's
// server: shared when it is set, else a server of its own over api with access
// a. It returns no handler when both are nil.
func Mounted(shared *server.Server, api API, a Access) []server.Handler {
	if shared == nil {
		if api == nil {
			return nil
		}

		shared = NewServer(api, a)
	}

	return []server.Handler{server.Mounted(routeService, k8sstatus.Codec{}, shared, server.Match{PathPrefix: k8s.PathPrefix})}
}

// newGates returns the adapters of the Kubernetes server for the stages of
// the pipeline. The data plane checks namespaces and admission itself.
func newGates(api API, a Access) server.Gates {
	return server.Gates{
		Cloud:          routeService,
		Clock:          api.Clock(),
		Codec:          k8sstatus.Codec{},
		EnforceAuth:    a.EnforceAuth,
		DefaultAuth:    authBearer,
		Authenticators: map[server.AuthScheme]server.Authenticator{authBearer: newAuthenticator(api, a)},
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
