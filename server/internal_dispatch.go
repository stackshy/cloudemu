package server

import (
	"context"
	"net/http"
)

// dispatchMark tells Run how a request got to the server. Run takes it off
// the context, so a request the handler sends on its own starts without one.
type dispatchMark struct {
	internal   bool
	unrecorded bool
}

type dispatchKey struct{}

// enter returns r without the mark on its context, and the mark. Only a
// request from Server.Internal keeps what WithInnerAudit asked for.
func enter(r *http.Request) (*http.Request, dispatchMark) {
	mark, ok := r.Context().Value(dispatchKey{}).(dispatchMark)
	if !ok || mark == (dispatchMark{}) {
		return r, dispatchMark{}
	}

	if !mark.internal {
		mark = dispatchMark{}
	}

	return r.WithContext(context.WithValue(r.Context(), dispatchKey{}, dispatchMark{})), mark
}

type arrivalKey struct{}

// keepArrival returns ctx remembering itself, as a request came to Run.
func keepArrival(ctx context.Context) context.Context {
	return context.WithValue(ctx, arrivalKey{}, ctx)
}

// Arrival returns the context the request of ctx had before the server marked
// it. A handler that serves several independent calls of one request, such as a
// batch, sends each one with it, so each counts as a request of its own.
func Arrival(ctx context.Context) context.Context {
	if arrived, ok := ctx.Value(arrivalKey{}).(context.Context); ok {
		return arrived
	}

	return ctx
}

// WithInnerAudit returns ctx for a sub-request sent through Server.Internal
// that says whether the audit stage records it. A sub-request is recorded
// unless its context says otherwise.
func WithInnerAudit(ctx context.Context, record bool) context.Context {
	mark, _ := ctx.Value(dispatchKey{}).(dispatchMark)
	mark.unrecorded = !record

	return context.WithValue(ctx, dispatchKey{}, mark)
}

// Internal returns the handler for sub-requests: requests a handler sends to
// other resources of the same cloud while it serves one itself. They run every
// stage but authenticate. The sub-request must carry the context of the
// request around it, where the caller is.
func (s *Server) Internal() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mark, _ := r.Context().Value(dispatchKey{}).(dispatchMark)
		mark.internal = true

		s.pipeline.serve(w, r.WithContext(context.WithValue(r.Context(), dispatchKey{}, mark)))
	})
}

// InternalRef is Server.Internal for a handler that is built before its
// server. The cloud gives it to the handler and calls Set once the server
// exists, before it serves.
type InternalRef struct{ h http.Handler }

// Set binds the reference to s.
func (ref *InternalRef) Set(s *Server) { ref.h = s.Internal() }

// ServeHTTP sends r through Server.Internal.
func (ref *InternalRef) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if ref.h == nil {
		panic("server: InternalRef used before Set")
	}

	ref.h.ServeHTTP(w, r)
}
