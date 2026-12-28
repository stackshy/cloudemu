package oci

import (
	"context"
	"net/http"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// scopeResolver reads the compartment a list names in its query and a create or
// a move in its body. A call on a resource names none.
type scopeResolver struct{}

func newScopeResolver() scopeResolver { return scopeResolver{} }

// Resolve implements server.ScopeResolver.
func (scopeResolver) Resolve(r *http.Request, c *server.Call) (context.Context, scope.Request, error) {
	c.Resource = r.URL.Path

	req, _ := scope.FromContext(r.Context())
	req.Scope.Compartment = r.URL.Query().Get("compartmentId")

	if req.Scope.Compartment != "" {
		return r.Context(), req, nil
	}

	named := bodyCompartments(r)
	if len(named) == 0 {
		return r.Context(), req, nil
	}

	req.Scope.Compartment = named[0]

	return context.WithValue(r.Context(), bodyCompartmentsKey{}, named), req, nil
}

// bodyCompartmentsKey holds the compartments the body of a call names, a
// []string: a create or a move names one, posted metric data one per entry.
type bodyCompartmentsKey struct{}
