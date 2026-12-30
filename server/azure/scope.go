package azure

import (
	"context"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// scopeResolver reads the subscription and resource group of an ARM path, and
// the parent resource of a data-plane call.
type scopeResolver struct{ dataPlane dataPlaneScope }

func newScopeResolver(s dataPlaneScope) scopeResolver { return scopeResolver{dataPlane: s} }

// Resolve puts the subscription in the request context, where the providers
// read whose operation a call starts. Data-plane paths have none; their parent is
// on the context instead, and an unknown one is an error.
func (s scopeResolver) Resolve(r *http.Request, c *server.Call) (context.Context, scope.Request, error) {
	ctx := r.Context()

	c.Resource = r.URL.Path
	c.Operation = armOperation(r.Method, r.URL.Path)

	segs := strings.SplitN(strings.TrimLeft(r.URL.Path, "/"), "/", 3) //nolint:mnd // subscriptions, id, rest
	if len(segs) > 1 && strings.EqualFold(segs[0], "subscriptions") {
		ctx = scope.WithSubscription(ctx, segs[1])
	}

	req, _ := scope.FromContext(ctx)

	if rp, ok := azurearm.ParsePath(r.URL.Path); ok {
		req.Scope.ResourceGroup = rp.ResourceGroup
	}

	if isControlPlane(r.URL.Path) {
		return ctx, req, nil
	}

	p, ok := s.dataPlane.parent(c.Route, r)
	if !ok {
		return ctx, req, nil
	}

	p, err := s.dataPlane.resolve(ctx, p)
	if err != nil {
		return ctx, req, err
	}

	req.DataPlane = p

	return scope.WithDataPlane(ctx, p), req, nil
}
