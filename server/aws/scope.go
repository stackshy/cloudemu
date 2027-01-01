package aws

import (
	"context"
	"net/http"

	"github.com/stackshy/cloudemu/v2/internal/endpointctx"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/sigv4"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// scopeResolver puts the region a request addresses on its context, which picks
// the handlers and the provider that serve it. It runs after the caller
// authenticated and refuses a region AWS does not have, or one that is not the
// region of the endpoint the request was sent to.
type scopeResolver struct{ regions *RegionSet }

func newScopeResolver(regions *RegionSet) scopeResolver { return scopeResolver{regions: regions} }

// Resolve implements server.ScopeResolver.
func (s scopeResolver) Resolve(r *http.Request, _ *server.Call) (context.Context, scope.Request, error) {
	ctx := r.Context()

	region := addressed(ctx)
	if !s.regions.Known(region) || otherEndpoint(r) {
		return nil, scope.Request{}, sigv4.ErrInvalidRegion()
	}

	if wantsBaseURL(r) {
		ctx = endpointctx.With(ctx, requestBaseURL(r))
	}

	ctx = scope.WithRegion(ctx, region)
	req, _ := scope.FromContext(ctx)

	return ctx, req, nil
}
