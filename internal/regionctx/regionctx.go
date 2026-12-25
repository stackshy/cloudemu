// Package regionctx reads and stamps the AWS region of a call for the AWS
// providers that still take it from the request context. The region lives on
// the one scope.Request carrier that server code stamps; this package only
// forwards to it, so the region and the rest of a call's scope never travel on
// separate context keys.
//
// RegionOr falls back to the provider's configured default when the request
// carried no region (an unsigned request, or the typed Go API with no HTTP
// request at all).
package regionctx

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/scope"
)

// WithRegion returns a copy of ctx whose scope.Request carries region. An empty
// region is not stored, so RegionOr falls back to the caller's default.
func WithRegion(ctx context.Context, region string) context.Context {
	return scope.WithRegion(ctx, region)
}

// RegionOr returns the region on ctx's scope.Request, or fallback when none is
// present. Backends pass their configured default (opts.Region).
func RegionOr(ctx context.Context, fallback string) string {
	return scope.RegionOr(ctx, fallback)
}
