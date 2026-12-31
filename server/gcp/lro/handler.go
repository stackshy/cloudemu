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
// masked as done or fabricated success on cancel/delete), Cancel is accepted
// but leaves a finished operation as it is, and Delete removes the completed
// operation's record so a later poll 404s. To do that the handler reads the
// provider's operation records and has the service that owns a record render
// its messages.
package lro

import (
	"encoding/json"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

const (
	pathPrefix    = "/v1/projects/"
	locationsSeg  = "locations"
	operationsSeg = "operations"
	cancelVerb    = "cancel"
)

// Missing names a google.longrunning.Operations method that a service's API
// does not have. All services share one host here, so the renderer declares it.
type Missing uint8

// The methods a service's API may lack. Every service has operations.get.
const (
	NoCancel Missing = 1 << iota
	NoDelete
)

// MethodProvider is optionally implemented by a gcprest.ResultRenderer whose
// service lacks operations.cancel or operations.delete.
type MethodProvider interface {
	MissingMethods() Missing
}

// lacksMethod reports whether service's API lacks the operations method selected
// by HTTP method (POST is only ever cancel).
func (h *Handler) lacksMethod(service, method string) bool {
	mp, ok := h.renderers[service].(MethodProvider)
	if !ok {
		return false
	}

	missing := mp.MissingMethods()

	switch method {
	case http.MethodPost:
		return missing&NoCancel != 0
	case http.MethodDelete:
		return missing&NoDelete != 0
	default:
		return false
	}
}

// Handler answers GET, POST …:cancel, and DELETE on location-scoped operation
// names.
type Handler struct {
	ops       opdriver.Operations // nil finds no operation
	renderers map[string]gcprest.ResultRenderer
}

// New returns the shared location-operations handler over ops. renderers maps
// the Service of a record to the codec of its response and metadata; a record
// without Result or Detail needs none.
func New(ops opdriver.Operations, renderers map[string]gcprest.ResultRenderer) *Handler {
	return &Handler{ops: ops, renderers: renderers}
}

// claims accepts GET, POST /v1/projects/{p}/locations/{l}/operations/{op}:cancel,
// and DELETE /v1/projects/{p}/locations/{l}/operations/{op}, every verb the
// google.longrunning.Operations service exposes on a location-scoped
// operation. Claiming all three verbs (not just GET) is what keeps the
// operations-minting handlers (artifactregistry, eventarc, memorystore,
// alloydb) from greedily answering a cancel/delete on an operation they never
// created; see the package doc.
func (*Handler) claims(r *http.Request) bool {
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

// Routes declares the location operations no other member serves.
func (h *Handler) Routes() []server.Route {
	return server.WithCodec(gcprest.OnePlatform, []server.Route{
		sharedpath.LocationOperations().Choose("longrunning", h.claims),
	})
}

// ServeHTTP dispatches Get/Cancel/Delete for a location-scoped operation. An
// operation name nobody made is 404 NOT_FOUND on every verb,
// matching real GCP instead of fabricating success.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	project, location, op, cancel, ok := parse(r.URL.Path)
	if !ok {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "malformed operation path"))
		return
	}

	name := "projects/" + project + "/locations/" + location + "/operations/" + op

	if h.ops == nil {
		notFound(w, name)
		return
	}

	switch {
	case cancel || r.Method == http.MethodDelete:
		op, err := h.ops.GetOperation(r.Context(), name)
		if err != nil {
			writeErr(w, name, err)
			return
		}

		if h.lacksMethod(op.Service, r.Method) {
			gcprest.WriteCErr(w, cerrors.New(cerrors.NotFound, "Method not found."))
			return
		}

		if cancel {
			_, err = h.ops.CancelOperation(r.Context(), name)
		} else {
			err = h.ops.DeleteOperation(r.Context(), name)
		}

		writeEmpty(w, name, err)
	default:
		h.serveGet(w, r, name)
	}
}

// serveGet implements Operations.Get.
func (h *Handler) serveGet(w http.ResponseWriter, r *http.Request, name string) {
	op, err := h.ops.GetOperation(r.Context(), name)
	if err != nil {
		writeErr(w, name, err)
		return
	}

	h.writeRecord(w, op)
}

// writeEmpty answers Operations.Cancel and Operations.Delete, whose response is
// empty. A cancel on a finished operation leaves its result untouched.
func writeEmpty(w http.ResponseWriter, name string, err error) {
	if err != nil {
		writeErr(w, name, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, map[string]any{})
}

func writeErr(w http.ResponseWriter, name string, err error) {
	if cerrors.IsNotFound(err) {
		notFound(w, name)
		return
	}

	gcprest.WriteCErr(w, err)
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

// notFound writes the NOT_FOUND envelope for an operation name nobody made
// or whose record is gone.
func notFound(w http.ResponseWriter, name string) {
	gcprest.WriteCErr(w, cerrors.New(cerrors.NotFound, "operation "+name+" not found"))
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
