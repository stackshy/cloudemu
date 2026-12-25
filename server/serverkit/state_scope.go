package serverkit

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"

	"google.golang.org/grpc"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

// parkAfterBytes is how much of a response a handler may write inside its
// write scope. A handler finishes its state changes before it streams more
// than this, flushes or hijacks, so the scope parks from then on and a slow
// client never holds up a snapshot.
const parkAfterBytes = 64 << 10

// wrapStateScope runs every request to a cloud listener or the Kubernetes
// data plane inside a write scope of the App's Gate. It is always installed,
// inside the admin control plane and the latency and VCR wrappers. The scope
// parks while the request body is read and once the response streams. With
// --persist its exit also hints the flusher: deliberately coarse, since a read
// like EC2 GET ?Action=CreateVpc can write.
func (a *App) wrapStateScope(h http.Handler, label string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, exit := a.gate.EnterContext(r.Context(), label)
		// Deferred, so a handler that changes state and then panics still
		// leaves its scope and marks the change.
		defer a.exitScope(exit)

		req := r.WithContext(ctx)
		if r.Body != nil && r.Body != http.NoBody {
			req.Body = &scopeBody{ReadCloser: r.Body, ctx: ctx}
		}

		h.ServeHTTP(&scopeWriter{ResponseWriter: w, ctx: ctx}, req)
	})
}

// exitScope ends a write scope and hints the flusher, which is a no-op
// without --persist.
func (a *App) exitScope(exit func()) {
	exit()
	a.markDirty()
}

// warnBusyWriters logs the writers still running when the final save starts.
// They outlived the shutdown timeout, so the save may miss what they change.
func (a *App) warnBusyWriters() {
	ws := a.gate.Writers()
	if a.flusher == nil || len(ws) == 0 {
		return
	}

	labels := make([]string, len(ws))
	for i, w := range ws {
		labels[i] = w.Label
	}

	fmt.Fprintf(a.out, "warning: final save of %s while writers still run: %s\n",
		a.cfg.StateFile, strings.Join(labels, ", "))
}

// scopeUnary runs a unary gRPC call inside a write scope, like an HTTP
// request, so a write that only reaches the gRPC listener is saved too.
func (a *App) scopeUnary(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	ctx, exit := a.gate.EnterContext(ctx, "grpc "+info.FullMethod)
	defer a.exitScope(exit)

	return handler(ctx, req)
}

// scopeStream runs a streaming gRPC call inside a write scope. The scope
// parks while the call waits for a message and from its first sent message
// on, as an HTTP response does once it streams.
func (a *App) scopeStream(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
	ctx, exit := a.gate.EnterContext(ss.Context(), "grpc "+info.FullMethod)
	defer a.exitScope(exit)

	return handler(srv, &scopeServerStream{ServerStream: ss, ctx: ctx})
}

type scopeServerStream struct {
	grpc.ServerStream

	ctx context.Context
}

func (s *scopeServerStream) Context() context.Context { return s.ctx }

func (s *scopeServerStream) RecvMsg(m any) error {
	resume := snapshot.Park(s.ctx)
	defer resume()

	return s.ServerStream.RecvMsg(m)
}

func (s *scopeServerStream) SendMsg(m any) error {
	_ = snapshot.Park(s.ctx) // stays parked until the call ends

	return s.ServerStream.SendMsg(m)
}

// scopeBody parks the write scope while the handler waits for request bytes.
type scopeBody struct {
	io.ReadCloser

	ctx context.Context
}

func (b *scopeBody) Read(p []byte) (int, error) {
	resume := snapshot.Park(b.ctx)
	defer resume()

	return b.ReadCloser.Read(p)
}

// scopeWriter parks the write scope for good once the response passes
// parkAfterBytes, flushes or is hijacked. It forwards http.Flusher,
// http.Hijacker and io.ReaderFrom, and Unwrap lets http.ResponseController
// reach the writer below.
type scopeWriter struct {
	http.ResponseWriter

	ctx     context.Context
	written int64
}

func (w *scopeWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *scopeWriter) Write(p []byte) (int, error) {
	w.count(int64(len(p)))

	return w.ResponseWriter.Write(p)
}

// count adds n response bytes and parks the scope once the total passes
// parkAfterBytes, before the bytes that pass it are written.
func (w *scopeWriter) count(n int64) {
	w.written += n
	if w.written > parkAfterBytes {
		_ = snapshot.Park(w.ctx)
	}
}

func (w *scopeWriter) Flush() { _ = w.FlushError() }

func (w *scopeWriter) FlushError() error {
	_ = snapshot.Park(w.ctx)

	return http.NewResponseController(w.ResponseWriter).Flush()
}

func (w *scopeWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	_ = snapshot.Park(w.ctx) // a hijacked connection stays parked

	return http.NewResponseController(w.ResponseWriter).Hijack()
}

// ReadFrom counts the copied bytes the same way Write does, while keeping the
// writer's own ReadFrom when it has one.
func (w *scopeWriter) ReadFrom(r io.Reader) (int64, error) {
	src := &countingReader{r: r, w: w}

	if rf, ok := w.ResponseWriter.(io.ReaderFrom); ok {
		return rf.ReadFrom(src)
	}

	return io.Copy(writerOnly{w.ResponseWriter}, src)
}

type countingReader struct {
	r io.Reader
	w *scopeWriter
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.w.count(int64(n))

	return n, err
}

// writerOnly hides any ReadFrom of the writer below, so io.Copy uses Write.
type writerOnly struct{ io.Writer }
