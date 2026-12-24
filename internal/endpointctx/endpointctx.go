// Package endpointctx carries the base URL a caller used to reach the emulator
// on a request context. Backends that must hand a caller-reachable link to a
// third party (an SNS SubscribeURL, for example) read it back with From; the
// typed Go API has no HTTP request, so From reports false there.
package endpointctx

import "context"

type key struct{}

// With returns a copy of ctx carrying the emulator base URL (scheme://host).
// An empty url is not stored.
func With(ctx context.Context, url string) context.Context {
	if url == "" {
		return ctx
	}

	return context.WithValue(ctx, key{}, url)
}

// From returns the base URL stamped on ctx and whether one was present.
func From(ctx context.Context) (string, bool) {
	u, ok := ctx.Value(key{}).(string)

	return u, ok && u != ""
}
