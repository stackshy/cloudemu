// Package requestmark identifies the calls that share one request's interceptor state.
package requestmark

import (
	"context"
	"sync"
)

type key struct{}

// New starts an independent request, even when ctx already belongs to one.
func New(ctx context.Context) context.Context {
	return context.WithValue(ctx, key{}, &sync.Map{})
}

// From returns the request's state, or nil for a context outside a request.
func From(ctx context.Context) *sync.Map {
	state, _ := ctx.Value(key{}).(*sync.Map)

	return state
}
