package server

import (
	"context"
	"net/http"
)

// GRPCCall is a gRPC call on its way through the Pipeline. The gRPC transport
// puts it on the context of the request that stands for the call, and only such
// a request reaches the routes with a Match.GRPCService.
type GRPCCall struct {
	// Service is the full service name, "google.bigtable.admin.v2.BigtableTableAdmin".
	Service string
	Method  string
	// Resource is the name or the parent the message carries (AIP-122), empty
	// when it has neither.
	Resource string
}

type grpcCallKey struct{}

// WithGRPCCall returns ctx with c on it.
func WithGRPCCall(ctx context.Context, c GRPCCall) context.Context {
	return context.WithValue(ctx, grpcCallKey{}, c)
}

// GRPCCallOf returns the call r stands for. ok is false for an HTTP request.
func GRPCCallOf(r *http.Request) (c GRPCCall, ok bool) {
	c, ok = r.Context().Value(grpcCallKey{}).(GRPCCall)

	return c, ok
}
