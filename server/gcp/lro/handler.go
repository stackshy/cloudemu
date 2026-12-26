// Package lro provides a shared long-running-operation poller for GCP
// location-scoped operations: GET, POST …:cancel, and DELETE on
// /v1/projects/{p}/locations/{l}/operations/{op}.
//
// In real GCP each service exposes its own operations endpoint on its own API
// host (alloydb.googleapis.com, artifactregistry.googleapis.com, …). CloudEmu
// collapses every service onto one HTTP server, so those per-service operation
// paths become indistinguishable by URL alone. Whichever handler is registered
// first (alloydb/gke) would greedily answer every location operation request
// and fabricate success for the ones it didn't create, shadowing
// artifactregistry, eventarc, memorystore, etc. This one handler, registered
// ahead of the service handlers, owns all location-scoped operation traffic,
// Get, Cancel, and Delete alike, uniformly.
//
// Every CloudEmu mutation completes synchronously, but a client that polls the
// returned operation name still expects real-GCP behaviors the handler must
// reproduce: the completed operation carries the typed result in its
// `response`, an operation name that was never created is 404 NOT_FOUND (not
// masked as done or fabricated success on cancel/delete), Cancel is accepted but
// leaves the operation as it is because it already completed, and Delete removes
// the completed operation's record so a later poll 404s. To do that the handler consults a
// shared Registry that each service populates when it creates an operation. A
// handler built without a Registry falls back to the legacy always-succeed
// response on every verb, so standalone per-service package servers (which
// register their own operations handler) are unaffected.
package lro

import (
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

const (
	pathPrefix    = "/v1/projects/"
	locationsSeg  = "locations"
	operationsSeg = "operations"
	cancelVerb    = "cancel"
)

// Missing names a google.longrunning.Operations method that a service's API
// does not have. All services share one host here, so the operation carries it.
type Missing uint8

// The methods a service's API may lack. Every service has operations.get.
const (
	NoCancel Missing = 1 << iota
	NoDelete
)

// entry is the recorded state of one operation: the typed response and metadata
// a done poll replays, and the methods the owning service's API lacks.
type entry struct {
	response any
	metadata any
	missing  Missing
}

// serves reports whether the owning service's API has the operations method an
// HTTP method selects on an operation path (POST is only ever cancel).
func (e entry) serves(method string) bool {
	switch method {
	case http.MethodPost:
		return e.missing&NoCancel == 0
	case http.MethodDelete:
		return e.missing&NoDelete == 0
	default:
		return true
	}
}

// Registry records the operations services create, keyed by the operation
// resource name (e.g. "projects/p/locations/l/operations/op-1"), so the
// shared poller can replay the typed response, 404 unknown names, and honor
// Cancel/Delete against a real operation. It is safe for concurrent use:
// services register operations while polls read and delete them.
type Registry struct {
	mu  sync.RWMutex
	ops map[string]entry
}

// NewRegistry returns an empty operation registry.
func NewRegistry() *Registry {
	return &Registry{ops: make(map[string]entry)}
}

// Register records a completed operation under its resource name together with
// the typed response a poller reads off the done operation. A method that returns
// no data, such as most deletes, registers google.protobuf.Empty; nil leaves the
// response out of the poll. A nil registry is a no-op, so a service wired without
// the shared poller (a standalone package server) is unaffected.
func (r *Registry) Register(name string, response any) {
	if r == nil {
		return
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	r.ops[name] = entry{response: response}
}

// RegisterWithMetadata is Register for a service whose operations also carry a
// typed metadata message (an OperationMetadata google.protobuf.Any), which a
// done poll then replays alongside the response. missing lists the operations
// methods the service's API does not have. A nil registry is a no-op.
func (r *Registry) RegisterWithMetadata(name string, response, metadata any, missing ...Missing) {
	if r == nil {
		return
	}

	e := entry{response: response, metadata: metadata}
	for _, m := range missing {
		e.missing |= m
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	r.ops[name] = e
}

// List returns the Operation envelopes registered under parent (a
// "projects/{p}/locations/{l}" prefix) that keep accepts, ordered by name.
func (r *Registry) List(parent string, keep func(response any) bool) []map[string]any {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var names []string

	for name, e := range r.ops {
		if strings.HasPrefix(name, parent+"/operations/") && keep(e.response) {
			names = append(names, name)
		}
	}

	slices.Sort(names)

	out := make([]map[string]any, 0, len(names))
	for _, name := range names {
		out = append(out, envelope(name, r.ops[name]))
	}

	return out
}

// lookup returns the recorded entry for name and whether it was registered. A
// nil registry has no entries.
func (r *Registry) lookup(name string) (e entry, found bool) {
	if r == nil {
		return entry{}, false
	}

	r.mu.RLock()
	defer r.mu.RUnlock()

	e, found = r.ops[name]

	return e, found
}

// delete removes a recorded operation, matching real GCP's Operations.Delete
// (only valid on a completed operation, which every CloudEmu operation already
// is). Reports whether name was registered.
func (r *Registry) delete(name string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()

	if _, ok := r.ops[name]; !ok {
		return false
	}

	delete(r.ops, name)

	return true
}

// Handler answers GET, POST …:cancel, and DELETE on location-scoped operation
// names.
type Handler struct {
	reg *Registry
}

// New returns the shared location-operations handler. When reg is non-nil the
// handler resolves only operations that were registered (404ing unknown names
// on every verb, and applying Get/Cancel/Delete against the registered
// entry); when reg is nil it answers every request with unconditional success
// (legacy standalone behavior).
func New(reg *Registry) *Handler { return &Handler{reg: reg} }

// Matches claims GET, POST /v1/projects/{p}/locations/{l}/operations/{op}:cancel,
// and DELETE /v1/projects/{p}/locations/{l}/operations/{op}, every verb the
// google.longrunning.Operations service exposes on a location-scoped
// operation. Claiming all three verbs (not just GET) is what keeps the
// operations-minting handlers (artifactregistry, eventarc, memorystore,
// alloydb) from greedily answering a cancel/delete on an operation they never
// created; see the package doc.
func (*Handler) Matches(r *http.Request) bool {
	_, _, op, cancel, ok := parse(r.URL.Path)
	if !ok {
		return false
	}

	switch r.Method {
	case http.MethodGet, http.MethodDelete:
		return op != "" && !cancel
	case http.MethodPost:
		return op != "" && cancel
	default:
		return false
	}
}

// ServeHTTP dispatches Get/Cancel/Delete for a location-scoped operation. An
// operation name that was never registered is 404 NOT_FOUND on every verb,
// matching real GCP instead of fabricating success, and so is a method the
// owning service's API does not have.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	project, location, op, cancel, ok := parse(r.URL.Path)
	if !ok {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "malformed operation path")
		return
	}

	name := "projects/" + project + "/locations/" + location + "/operations/" + op

	if h.reg == nil {
		writeLegacy(w, name, cancel, r.Method)
		return
	}

	e, found := h.reg.lookup(name)
	if !found {
		notFound(w, name)
		return
	}

	switch {
	case !e.serves(r.Method):
		gcprest.WriteError(w, http.StatusNotFound, "notFound", "Method not found.")
	case cancel:
		serveCancel(w)
	case r.Method == http.MethodDelete:
		h.serveDelete(w, name)
	default:
		writeDone(w, name, e)
	}
}

// ServeGet answers Operations.Get for name from reg. It serves the services
// whose operation paths this Handler does not route (Cloud Run and Functions
// gen2 under /v2, Functions gen1 and Service Networking at the service root
// /v1/operations/{op}), so their polls replay the stored operation too. A name
// that was never registered, or a nil reg, is 404 NOT_FOUND.
func ServeGet(w http.ResponseWriter, reg *Registry, name string) {
	e, found := reg.lookup(name)
	if !found {
		notFound(w, name)
		return
	}

	writeDone(w, name, e)
}

// serveCancel implements Operations.Cancel. Google makes a best effort to cancel
// and answers an empty success body even when the operation has already
// completed; the operation then keeps its result. Every operation here is
// complete when it is registered, so there is nothing left to cancel.
func serveCancel(w http.ResponseWriter) {
	gcprest.WriteJSON(w, http.StatusOK, map[string]any{})
}

// serveDelete implements Operations.Delete: removes a completed operation's
// record, so a subsequent poll 404s, matching real GCP.
func (h *Handler) serveDelete(w http.ResponseWriter, name string) {
	if !h.reg.delete(name) {
		notFound(w, name)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, map[string]any{})
}

// notFound writes the NOT_FOUND envelope for an operation name that was never
// registered (or was already deleted).
func notFound(w http.ResponseWriter, name string) {
	gcprest.WriteError(w, http.StatusNotFound, "notFound", "operation "+name+" not found")
}

// writeLegacy answers a nil-registry (standalone) handler: every verb
// succeeds unconditionally, matching CloudEmu's pre-registry behavior.
func writeLegacy(w http.ResponseWriter, name string, cancel bool, method string) {
	if cancel || method == http.MethodDelete {
		gcprest.WriteJSON(w, http.StatusOK, map[string]any{})
		return
	}

	writeDone(w, name, entry{})
}

// writeDone writes a completed operation.
func writeDone(w http.ResponseWriter, name string, e entry) {
	gcprest.WriteJSON(w, http.StatusOK, envelope(name, e))
}

// envelope builds a completed operation. It returns a superset that satisfies
// both operation schemas served here: google.longrunning.Operation reads `done`
// (artifactregistry, eventarc, memorystore, alloydb) while GKE's
// container.Operation reads `status`.
func envelope(name string, e entry) map[string]any {
	body := map[string]any{
		"name":   name,
		"done":   true,
		"status": "DONE",
	}

	if e.metadata != nil {
		body["metadata"] = e.metadata
	}

	if e.response != nil {
		body["response"] = e.response
	}

	return body
}

// parse splits /v1/projects/{p}/locations/{l}/operations/{op}[:cancel].
func parse(urlPath string) (project, location, op string, cancel, ok bool) {
	if len(urlPath) < len(pathPrefix) || urlPath[:len(pathPrefix)] != pathPrefix {
		return "", "", "", false, false
	}

	parts := strings.Split(urlPath[len(pathPrefix):], "/")
	// [project, locations, {l}, operations, {op}[:cancel]]
	const want = 5
	if len(parts) != want || parts[1] != locationsSeg || parts[3] != operationsSeg {
		return "", "", "", false, false
	}

	last := parts[4]

	if idx := strings.LastIndex(last, ":"); idx >= 0 {
		if last[idx+1:] != cancelVerb {
			return "", "", "", false, false
		}

		return parts[0], parts[2], last[:idx], true, true
	}

	return parts[0], parts[2], last, false, true
}
