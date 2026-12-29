package driver

import "context"

type clientTokenKey struct{}

// WithClientToken returns a copy of ctx carrying the client token a request was
// sent with. Every APS write takes one, but only a create replays by it, so the
// other operations have no parameter for it. The service checks the format of a
// token that is present, the empty one included, on every operation that takes
// one.
func WithClientToken(ctx context.Context, token string) context.Context {
	return context.WithValue(ctx, clientTokenKey{}, token)
}

// ClientTokenFrom returns the client token on ctx and whether there is one.
func ClientTokenFrom(ctx context.Context) (string, bool) {
	token, ok := ctx.Value(clientTokenKey{}).(string)

	return token, ok
}
