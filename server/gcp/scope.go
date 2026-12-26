package gcp

import (
	"context"
	"net/http"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// scopeResolver reads the project of a resource path. The handlers still put
// it in the request context themselves, each for the paths it serves.
type scopeResolver struct{}

func newScopeResolver() scopeResolver { return scopeResolver{} }

// Resolve implements server.ScopeResolver.
func (scopeResolver) Resolve(r *http.Request, c *server.Call) (context.Context, scope.Request, error) {
	c.Resource = r.URL.Path

	req, _ := scope.FromContext(r.Context())
	req.Project = scope.FromPath(r.URL.Path)

	return r.Context(), req, nil
}
