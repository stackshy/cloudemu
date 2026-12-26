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
// masked as done or fabricated success on cancel/delete), Cancel flips a done
// operation's terminal state to canceled, and Delete removes the completed
// operation's record so a later poll 404s. To do that the handler reads the
// provider's operation records and has the service that owns a record render
// its messages. The services that do not write records yet register their
// operations with a shared Registry instead, which the handler asks when there
// is no record. A handler with neither falls back to the legacy always-succeed
// response on every verb, so standalone per-service package servers (which
// register their own operations handler) are unaffected.
package lro

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

const (
	pathPrefix    = "/v1/projects/"
	locationsSeg  = "locations"
	operationsSeg = "operations"
	cancelVerb    = "cancel"
)

// entry is the recorded state of one operation: the typed response a done
// poll replays, and whether Cancel has since been called on it.
type entry struct {
	response any
	metadata any
	canceled bool
}

// Registry records the operations services create, keyed by the operation
// resource name (e.g. "projects/p/locations/l/operations/op-1"), so the
// shared poller can replay the typed response, 404 unknown names, and honor
// Cancel/Delete against a real operation. It is safe for concurrent use:
// services register operations while polls read and mutate them.
type Registry struct {
	mu  sync.RWMutex
	ops map[string]entry
}

// NewRegistry returns an empty operation registry.
func NewRegistry() *Registry {
	return &Registry{ops: make(map[string]entry)}
}

// Register records a completed operation under its resource name together with
// the typed response a poller reads off the done operation (nil for operations
// whose result is empty, e.g. deletes). A nil registry is a no-op, so a service
// wired without the shared poller (a standalone package server) is unaffected.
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
// done poll then replays alongside the response. A nil registry is a no-op.
func (r *Registry) RegisterWithMetadata(name string, response, metadata any) {
	if r == nil {
		return
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	r.ops[name] = entry{response: response, metadata: metadata}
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

// lookup returns the recorded entry for name and whether it was registered.
func (r *Registry) lookup(name string) (e entry, found bool) {
	if r == nil {
		return entry{}, false
	}

	r.mu.RLock()
	defer r.mu.RUnlock()

	e, found = r.ops[name]

	return e, found
}

// cancel marks a recorded operation canceled, matching real GCP's
// best-effort Operations.Cancel: since CloudEmu completes every mutation
// synchronously, the operation is already done, so canceling only flips its
// terminal state for a subsequent Get. Reports whether name was registered.
func (r *Registry) cancel(name string) bool {
	if r == nil {
		return false
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	e, ok := r.ops[name]
	if !ok {
		return false
	}

	e.canceled = true
	r.ops[name] = e

	return true
}

// delete removes a recorded operation, matching real GCP's Operations.Delete
// (only valid on a completed operation, which every CloudEmu operation already
// is). Reports whether name was registered.
func (r *Registry) delete(name string) bool {
	if r == nil {
		return false
	}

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
	ops       opdriver.Operations // nil in a standalone package server
	renderers map[string]gcprest.ResultRenderer
	reg       *Registry // the services without records; nil when none is wired
}

// New returns the shared location-operations handler over ops. renderers maps
// the Service of a record to the codec of its response and metadata; a record
// without Result or Detail needs none.
func New(ops opdriver.Operations, renderers map[string]gcprest.ResultRenderer) *Handler {
	return &Handler{ops: ops, renderers: renderers}
}

// SetOperationRegistry adds the operations of the services that do not write
// records yet. The handler asks reg for a name that has no record.
func (h *Handler) SetOperationRegistry(reg *Registry) { h.reg = reg }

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
// matching real GCP instead of fabricating success.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	project, location, op, cancel, ok := parse(r.URL.Path)
	if !ok {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "malformed operation path")
		return
	}

	name := "projects/" + project + "/locations/" + location + "/operations/" + op

	if h.ops == nil && h.reg == nil {
		writeLegacy(w, name, cancel, r.Method)
		return
	}

	if h.ops != nil && h.serveRecord(w, r, name, cancel) {
		return
	}

	switch {
	case cancel:
		h.serveCancel(w, name)
	case r.Method == http.MethodDelete:
		h.serveDelete(w, name)
	default:
		h.serveGet(w, name)
	}
}

// serveRecord applies the request to the record named name. It reports false,
// with nothing written, when there is none.
func (h *Handler) serveRecord(w http.ResponseWriter, r *http.Request, name string, cancel bool) bool {
	var (
		op  *opdriver.Operation
		err error
	)

	switch {
	case cancel:
		_, err = h.ops.CancelOperation(r.Context(), name)
	case r.Method == http.MethodDelete:
		err = h.ops.DeleteOperation(r.Context(), name)
	default:
		op, err = h.ops.GetOperation(r.Context(), name)
	}

	switch {
	case cerrors.IsNotFound(err):
		return false
	case err != nil:
		gcprest.WriteCErr(w, err)
	case op != nil:
		h.writeRecord(w, op)
	default:
		gcprest.WriteJSON(w, http.StatusOK, map[string]any{})
	}

	return true
}

// writeRecord answers a poll with op, rendered by the service that owns it.
func (h *Handler) writeRecord(w http.ResponseWriter, op *opdriver.Operation) {
	var response, metadata json.RawMessage

	if rd := h.renderers[op.Service]; rd != nil {
		var err error
		if response, metadata, err = rd.RenderOperationResult(op); err != nil {
			gcprest.WriteCErr(w, err)
			return
		}
	} else if op.Result != nil || op.Detail != nil {
		gcprest.WriteCErr(w, cerrors.Newf(cerrors.Internal, "operation %s: service %q has no result renderer", op.Name, op.Service))
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, gcprest.LongRunning(op, response, metadata))
}

// serveGet implements Operations.Get.
func (h *Handler) serveGet(w http.ResponseWriter, name string) {
	ServeGet(w, h.reg, name)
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

// serveCancel implements Operations.Cancel. Real GCP makes a best-effort
// cancel and returns an empty success body even when the operation has
// already completed; CloudEmu's operations are always already complete, so
// cancel just flips the terminal state a later Get reports.
func (h *Handler) serveCancel(w http.ResponseWriter, name string) {
	if !h.reg.cancel(name) {
		notFound(w, name)
		return
	}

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

// envelope renders a registry entry with the codec records use.
func envelope(name string, e entry) map[string]any {
	return gcprest.LongRunning(&opdriver.Operation{Name: name, Canceled: e.canceled}, rawJSON(e.response), rawJSON(e.metadata))
}

// rawJSON is v as JSON, nil for no message.
func rawJSON(v any) json.RawMessage {
	if v == nil {
		return nil
	}

	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}

	return raw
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
