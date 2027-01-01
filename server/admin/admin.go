// Package admin serves the cloudemu control plane at /_cloudemu/*, in front of
// a hot-swappable backend handler.
//
// It exists for the standalone server (cmd/cloudemu): out-of-process or
// parallel test suites share one long-lived process, so they need a way to get
// a clean slate between tests without restarting it. A POST to
// /_cloudemu/reset runs a caller-supplied reset, which rebuilds every provider
// backend to empty state and swaps it in atomically, so in-flight requests
// finish against the old state while new requests see the fresh one.
//
// State lifecycle only lives here; the wire handlers and the core server.Server
// are untouched. In-process users don't need this: they just construct a fresh
// provider.
package admin

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/features/chaos"
	"github.com/stackshy/cloudemu/v2/features/inject"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/persist"
)

// Prefix is the reserved path space for the control plane. No emulated cloud
// API uses it, so it never collides with a real SDK request.
const Prefix = "/_cloudemu/"

// maxFixtureBytes caps a seed request body.
const maxFixtureBytes = 32 << 20 // 32 MiB

// healthEndpoint is the liveness probe, the one control endpoint that stays
// open when RequireToken is set.
const healthEndpoint = "health"

// errorKey is the JSON field every control-plane error body uses.
const errorKey = "error"

// statusKey is the JSON field that says what an endpoint did.
const statusKey = "status"

// statusStopped is the status of a stopped fault.
const statusStopped = "stopped"

// Backend is a hot-swappable http.Handler. Requests read the current handler
// under a read lock; Swap replaces it under a write lock. A zero Backend is not
// usable; construct with NewBackend.
type Backend struct {
	mu sync.RWMutex
	h  http.Handler
}

// NewBackend wraps an initial handler.
func NewBackend(h http.Handler) *Backend {
	return &Backend{h: h}
}

// Swap atomically replaces the current handler. In-flight requests already
// dispatched to the old handler are unaffected.
func (b *Backend) Swap(h http.Handler) {
	b.mu.Lock()
	b.h = h
	b.mu.Unlock()
}

// ServeHTTP dispatches to the current handler.
func (b *Backend) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.mu.RLock()
	h := b.h
	b.mu.RUnlock()
	h.ServeHTTP(w, r)
}

// SnapshotFunc takes a snapshot of the whole emulator and returns the function
// that writes it as a bundle. The snapshot is taken when it returns, and an
// error means there is none. The bundle describes itself with name unless that
// is empty.
type SnapshotFunc func(ctx context.Context, name string) (write func(w io.Writer) error, err error)

// RestoreFunc replaces the state of the whole emulator with the bundle, all of
// it or nothing.
type RestoreFunc func(bundle io.Reader) (warnings []string, err error)

// Control fronts a Backend with the /_cloudemu control plane. Requests outside
// the control prefix pass through to the backend unchanged. reset is shared
// across every provider's Control so a single call rebuilds the whole emulator.
// seed applies a fixture body to this provider's drivers, on the request's
// context, and returns how many top-level resources it created; a nil seed
// disables the seed endpoint (501).
type Control struct {
	backend  *Backend
	reset    func() (warnings []string, err error)
	seed     func(ctx context.Context, fixture []byte) (int, error)
	snapshot SnapshotFunc
	restore  RestoreFunc
	extra    http.Handler

	// healthCheck adds fields to the health answer and says whether serve is
	// healthy; nil means it is. Set through SetHealthCheck.
	healthCheck func() (fields map[string]any, ok bool)

	// tokenSum is the SHA-256 of the admin bearer token, or nil when the
	// control plane is open. Set through RequireToken.
	tokenSum []byte

	// injector and chaos are the fault interceptors of the providers, or nil
	// when the server has none. Set through SetFaults.
	injector *inject.Injector
	chaos    *chaos.Engine
}

// NewControl wraps backend with the control plane. reset must rebuild every
// backend (including this one) to a clean state. seed, export and restore may
// each be nil, which disables the corresponding endpoint. The warnings of reset
// and restore are what went wrong with the replaced state after the new one was
// in place. extra, if non-nil, handles any /_cloudemu/* path the built-in
// endpoints don't (e.g. the network-topology endpoints); a nil extra leaves
// those paths a 404.
func NewControl(
	backend *Backend,
	reset func() (warnings []string, err error),
	seed func(ctx context.Context, fixture []byte) (int, error),
	export SnapshotFunc,
	restore RestoreFunc,
	extra http.Handler,
) *Control {
	return &Control{backend: backend, reset: reset, seed: seed, snapshot: export, restore: restore, extra: extra}
}

// SetHealthCheck puts the fields check returns in the health answer, such as
// the state file and the error of a failed save, and makes it a 503 with
// {"status":"unhealthy"} while check is not ok. Call it before serving.
func (c *Control) SetHealthCheck(check func() (fields map[string]any, ok bool)) {
	c.healthCheck = check
}

// RequireToken makes every control endpoint except health demand
// "Authorization: Bearer <token>". serve turns it on with --enforce-auth, so a
// caller without the token can't dump state (IAM secrets included) or replace
// it. health stays open as a liveness probe. An empty token leaves the control
// plane open. Call it before serving.
func (c *Control) RequireToken(token string) {
	if token == "" {
		c.tokenSum = nil

		return
	}

	sum := sha256.Sum256([]byte(token))
	c.tokenSum = sum[:]
}

// authorized reports whether r carries the admin token. Both sides are hashed
// first so the constant-time compare also hides the token length.
func (c *Control) authorized(r *http.Request) bool {
	if c.tokenSum == nil {
		return true
	}

	scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	token = strings.TrimSpace(token)

	if !ok || !strings.EqualFold(scheme, "Bearer") || token == "" {
		return false
	}

	sum := sha256.Sum256([]byte(token))

	return subtle.ConstantTimeCompare(sum[:], c.tokenSum) == 1
}

// ServeHTTP routes control-plane paths to the control handler and everything
// else to the wrapped backend.
func (c *Control) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, Prefix) {
		c.serveControl(w, r)
		return
	}
	c.backend.ServeHTTP(w, r)
}

func (c *Control) serveControl(w http.ResponseWriter, r *http.Request) {
	endpoint := strings.TrimPrefix(r.URL.Path, Prefix)
	if endpoint != healthEndpoint && !c.authorized(r) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="cloudemu-admin"`)
		writeJSON(w, http.StatusUnauthorized, map[string]string{
			errorKey: "admin endpoints require the admin token: send Authorization: Bearer <token>",
		})

		return
	}

	if c.serveFaults(w, r, endpoint) {
		return
	}

	switch endpoint {
	case "reset":
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{errorKey: "reset requires POST"})
			return
		}

		warnings, err := c.reset()
		if err != nil {
			WriteStateError(w, http.StatusInternalServerError, err)
			return
		}

		WriteInstalled(w, "reset", warnings)
	case healthEndpoint:
		c.serveHealth(w)
	case "seed":
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{errorKey: "seed requires POST"})
			return
		}
		if c.seed == nil {
			writeJSON(w, http.StatusNotImplemented, map[string]string{errorKey: "seeding is not available on this server"})
			return
		}
		// Read one byte past the cap so an over-limit body is a clear 413
		// rather than a silently-truncated body that fails JSON parsing.
		fixture, err := io.ReadAll(io.LimitReader(r.Body, maxFixtureBytes+1))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{errorKey: "read fixture: " + err.Error()})
			return
		}
		if len(fixture) > maxFixtureBytes {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{errorKey: "fixture exceeds 32 MiB"})
			return
		}

		applied, err := c.seed(r.Context(), fixture)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{errorKey: err.Error()})
			return
		}

		writeJSON(w, http.StatusOK, map[string]any{statusKey: "seeded", "applied": applied})
	case "snapshot":
		c.serveSnapshot(w, r)
	default:
		if c.extra != nil {
			c.extra.ServeHTTP(w, r)
			return
		}

		writeJSON(w, http.StatusNotFound, map[string]string{errorKey: "unknown control endpoint"})
	}
}

// serveFaults answers the inject and chaos endpoints and reports whether
// endpoint was one of them.
func (c *Control) serveFaults(w http.ResponseWriter, r *http.Request, endpoint string) bool {
	name, id, _ := strings.Cut(endpoint, "/")

	switch {
	case endpoint == injectEndpoint && c.injector != nil:
		c.serveInject(w, r)
	case name == chaosEndpoint && c.chaos != nil:
		c.serveChaos(w, r, id)
	default:
		return false
	}

	return true
}

// serveHealth answers 200 {"status":"ok"}, or 503 while the health check is
// not ok, both with its fields.
func (c *Control) serveHealth(w http.ResponseWriter) {
	body, code := map[string]any{statusKey: "ok"}, http.StatusOK

	if c.healthCheck != nil {
		fields, ok := c.healthCheck()
		if !ok {
			body[statusKey], code = "unhealthy", http.StatusServiceUnavailable
		}

		maps.Copy(body, fields)
	}

	writeJSON(w, code, body)
}

// serveSnapshot handles GET /_cloudemu/snapshot (export the whole-emulator state
// as a bundle, named with ?name=) and POST /_cloudemu/snapshot (replace it from
// the posted bundle). Both act on every provider, like reset, so a call to any
// provider port covers the whole emulator. Bundles are streamed and have no size
// limit.
func (c *Control) serveSnapshot(w http.ResponseWriter, r *http.Request) {
	if c.snapshot == nil || c.restore == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{errorKey: "snapshots are not available on this server"})
		return
	}

	switch r.Method {
	case http.MethodGet:
		write, err := c.snapshot(r.Context(), r.URL.Query().Get("name"))
		if err != nil {
			WriteStateError(w, http.StatusInternalServerError, err)
			return
		}

		w.Header().Set("Content-Type", "application/json")

		if err := write(w); err != nil {
			// The status is sent. Cut the connection, so the client does not
			// take what it has for the whole bundle.
			panic(http.ErrAbortHandler)
		}
	case http.MethodPost:
		warnings, err := c.restore(r.Body)
		if err != nil {
			// A client that is still sending would miss the answer.
			_, _ = io.Copy(io.Discard, r.Body)

			WriteStateError(w, http.StatusBadRequest, err)
			return
		}

		WriteInstalled(w, "restored", warnings)
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{errorKey: "snapshot requires GET or POST"})
	}
}

// WriteInstalled answers a reset, restore or rewind that replaced the state,
// with its warnings if it has any.
func WriteInstalled(w http.ResponseWriter, status string, warnings []string) {
	body := map[string]any{statusKey: status}
	if len(warnings) > 0 {
		body["warnings"] = warnings
	}

	writeJSON(w, http.StatusOK, body)
}

// WriteStateError answers a snapshot that was not taken and a reset, restore or
// rewind that changed nothing: 503 with Retry-After when the writers or a
// service did not come to rest, 400 with every failure of a snapshot that does
// not load, and otherwise status.
func WriteStateError(w http.ResponseWriter, status int, err error) {
	body := map[string]any{errorKey: err.Error()}

	if snapshot.IsBusy(err) || persist.Stuck(err) != nil {
		w.Header().Set("Retry-After", "1")

		status = http.StatusServiceUnavailable
	} else if failed := persist.Failures(err); failed != nil {
		failures := make([]string, len(failed))
		for i, f := range failed {
			failures[i] = f.Error()
		}

		body["failures"] = failures
		status = http.StatusBadRequest
	}

	writeJSON(w, status, body)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
