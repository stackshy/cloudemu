package authctx

import "context"

// The kinds of a Caller.
const (
	KindUser           = "user"
	KindRole           = "role"
	KindServiceAccount = "service-account"
	KindApp            = "app"
	KindAnonymous      = "anonymous"
)

// Caller is who sent a request, in the same shape for every cloud. The
// authenticate stage puts it on the request context beside the cloud's own
// principal, and later stages read it from there.
type Caller struct {
	Cloud string
	// Kind is one of the Kind constants.
	Kind string
	// ID is the cloud's id of the caller: an ARN, an object id, an email, an OCID.
	ID string
	// AccessKey is the id of the key that signed the request, if any.
	AccessKey string
	// Display is the name an audit record shows.
	Display string
}

type callerKey struct{}

// WithCaller returns a copy of ctx carrying c.
//
//nolint:gocritic // by value like the other principals.
func WithCaller(ctx context.Context, c Caller) context.Context {
	return context.WithValue(ctx, callerKey{}, c)
}

// CallerFrom returns the caller on ctx, or ok=false when the request was not
// authenticated.
func CallerFrom(ctx context.Context) (Caller, bool) {
	c, ok := ctx.Value(callerKey{}).(Caller)

	return c, ok
}
