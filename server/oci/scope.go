package oci

import (
	"context"
	"net/http"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// scopeResolver reads the compartment a list names in its query. A create
// names it in the body and a call on a resource not at all, so those carry
// none.
type scopeResolver struct{}

func newScopeResolver() scopeResolver { return scopeResolver{} }

// Resolve implements server.ScopeResolver.
func (scopeResolver) Resolve(r *http.Request, c *server.Call) (context.Context, scope.Request, error) {
	c.Resource = r.URL.Path

	req, _ := scope.FromContext(r.Context())
	req.Scope.Compartment = r.URL.Query().Get("compartmentId")

	return r.Context(), req, nil
}
