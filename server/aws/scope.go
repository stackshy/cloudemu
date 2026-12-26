package aws

import (
	"context"
	"net/http"

	"github.com/stackshy/cloudemu/v2/internal/endpointctx"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// scopeResolver reads the region the caller addresses and stamps it on the
// request context, so backends stamp resources and ARNs with that region
// rather than the emulator's fixed default. An unsigned request carries no
// region, leaving the context untouched so backends fall back to their
// configured default. The one exception is an ECR registry v2 request (docker
// sends no SigV4), whose region is named by its Host.
type scopeResolver struct{}

func newScopeResolver() scopeResolver { return scopeResolver{} }

// Resolve implements server.ScopeResolver.
func (scopeResolver) Resolve(r *http.Request, _ *server.Call) (context.Context, scope.Request, error) {
	ctx := r.Context()

	if wantsBaseURL(r) {
		ctx = endpointctx.With(ctx, requestBaseURL(r))
	}

	if region := requestRegion(r); region != "" {
		ctx = scope.WithRegion(ctx, region)
	}

	req, _ := scope.FromContext(ctx)

	return ctx, req, nil
}
