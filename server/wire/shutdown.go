package wire

import "context"

type shutdownKey struct{}

// WithShutdown returns a copy of ctx that carries the server's shutdown
// context. A server installs it as the base context of every request and
// cancels shutdown when a graceful shutdown begins, so long-lived handlers
// (event streams, watches) can end promptly instead of holding the shutdown
// open until its timeout. Unlike canceling the request context, it leaves
// ordinary in-flight requests untouched.
func WithShutdown(ctx, shutdown context.Context) context.Context {
	return context.WithValue(ctx, shutdownKey{}, shutdown)
}

// Shutdown returns the context that ends when the serving process begins
// shutting down. It never ends when ctx carries none, e.g. under httptest or
// an embedding application's own server. A handler ends its stream or long poll
// with UntilShutdown.
func Shutdown(ctx context.Context) context.Context {
	if s, ok := ctx.Value(shutdownKey{}).(context.Context); ok {
		return s
	}

	return context.Background()
}

// UntilShutdown returns ctx for a handler that waits: it also ends when the
// serving process begins shutting down. The caller must call cancel.
func UntilShutdown(ctx context.Context) (waiting context.Context, cancel context.CancelFunc) {
	waiting, end := context.WithCancel(ctx)
	stop := context.AfterFunc(Shutdown(ctx), end)

	return waiting, func() {
		stop()
		end()
	}
}
