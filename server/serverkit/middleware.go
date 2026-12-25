package serverkit

import (
	"log"
	"net/http"
	"time"
)

// wrap optionally decorates a provider handler with request logging. When
// logging is off it returns the handler unchanged, so there is zero overhead on
// the hot path.
func wrap(h http.Handler, provider string, logReqs bool) http.Handler {
	if !logReqs {
		return h
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		h.ServeHTTP(sw, r)
		// The request method/path are the intended content of a local dev access
		// log, not an untrusted sink; this is opt-in via --log-requests.
		//nolint:gosec // G706: local dev request log of the request line
		log.Printf("[%s] %s %s → %d (%s)", provider, r.Method, r.URL.Path, sw.status, time.Since(start).Round(time.Microsecond))
	})
}

// wrapListener is the request chain of one cloud listener or the Kubernetes
// data plane, outermost first: latency, VCR, the state scope, the request log.
// It runs inside the admin Control, so /_cloudemu is never delayed, recorded
// or counted as a write.
func (a *App) wrapListener(h http.Handler, label string) http.Handler {
	return a.wrapLatency(a.wrapVCR(a.wrapStateScope(wrap(h, label, a.cfg.LogRequests), label), label))
}

// wrapLatency delays every emulated wire request by the configured --latency
// duration, so the standalone/Docker path honors the same artificial-latency
// simulation the typed library's portable layer applies per op. It is applied
// inside the backend swap chain, outside the state scope so the sleep never
// holds a write scope, and BEFORE the admin Control fronts the backend, so the
// /_cloudemu control plane (health/reset/snapshot/...) is never delayed. Latency simulation is for the emulated cloud APIs, not the
// control plane. When latency is unset (0) the handler is returned unchanged, so
// there is zero overhead on the hot path. The sleep is a real per-request
// time.Sleep, the point of latency simulation, and it honors request
// cancellation so a client that gives up doesn't pin the goroutine for the full
// delay.
func (a *App) wrapLatency(h http.Handler) http.Handler {
	d := a.cfg.Latency
	if d <= 0 {
		return h
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(d):
		case <-r.Context().Done():
		}

		h.ServeHTTP(w, r)
	})
}

// statusWriter captures the first response status for logging while remaining a
// transparent http.ResponseWriter. Write is not overridden; it promotes from
// the embedded writer, so a handler that writes a body without an explicit
// WriteHeader is logged as the default 200.
type statusWriter struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (w *statusWriter) WriteHeader(code int) {
	if !w.wroteHeader {
		w.status = code
		w.wroteHeader = true
	}

	w.ResponseWriter.WriteHeader(code)
}

// Unwrap exposes the underlying writer to http.ResponseController, so a
// streaming handler can still flush through request logging.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
