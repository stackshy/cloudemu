// Package servicenetworking implements the GCP Service Networking REST API
// (servicenetworking.googleapis.com).
//
// Private services access is how a VPC reaches Google-managed services over
// internal addresses, a managed database peered into the caller's network,
// for instance. A caller sets a connection up while building the network and
// removes it while tearing the network down, so an unimplemented API blocks
// the teardown rather than just the feature.
//
// The connections live in the provider (providers/gcp/servicenetworking),
// keyed by service and consumer network; this handler only translates the protocol.
package servicenetworking

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	snprov "github.com/stackshy/cloudemu/v2/providers/gcp/servicenetworking"
	"github.com/stackshy/cloudemu/v2/server/gcp/lro"
	"github.com/stackshy/cloudemu/v2/server/gcp/opmeta"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

// basePrefix identifies a Service Networking request.
const basePrefix = "/v1/services/"

// connectionsSegment is the sub-collection this handler serves.
const connectionsSegment = "/connections"

// opPrefix starts every operation path this handler mints. Cloud Functions
// gen1 also serves /v1/operations/{op}, so the "sn-" id prefix is what lets
// this handler claim only its own polls.
const opPrefix = "/v1/operations/sn-"

// connectionTypeURL is the Any type of a create or patch operation's response.
const connectionTypeURL = "type.googleapis.com/google.cloud.servicenetworking.v1.Connection"

// deleteVerb is an accepted alias suffix on a deleteConnection call.
const deleteVerb = ":deleteConnection"

// Handler serves the Service Networking REST surface.
type Handler struct {
	sn *snprov.Mock
	// ops records every operation this handler mints so a poll replays it and
	// an unknown name is 404 NOT_FOUND.
	ops *lro.Registry
}

// New returns a Service Networking handler over the provider's connections.
func New(sn *snprov.Mock) *Handler {
	return &Handler{sn: sn, ops: lro.NewRegistry()}
}

// SetOperationRegistry records this handler's operations in the server-wide
// registry instead of its own.
func (h *Handler) SetOperationRegistry(reg *lro.Registry) { h.ops = reg }

// Matches claims /v1/services/{service}/connections... requests and GET polls
// of the operations this handler mints.
func (*Handler) Matches(r *http.Request) bool {
	if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, opPrefix) {
		return true
	}

	return strings.HasPrefix(r.URL.Path, basePrefix) &&
		strings.Contains(r.URL.Path, connectionsSegment)
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, opPrefix) {
		lro.ServeGet(w, h.ops, strings.TrimPrefix(r.URL.Path, "/v1/"))
		return
	}

	service, peering := splitPath(r.URL.Path)

	switch r.Method {
	case http.MethodGet:
		h.list(w, r, service)
	case http.MethodPost:
		// The API maps deleteConnection to POST on a single connection, and
		// create to POST on the collection.
		if peering != "" {
			h.deleteConnection(w, r, service, peering)
			return
		}

		h.create(w, r, service)
	case http.MethodPatch, http.MethodPut:
		h.patch(w, r, service, peering)
	case http.MethodDelete:
		h.disconnect(w, service, peering, r.URL.Query().Get("network"))
	default:
		writeError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
	}
}

// splitPath splits /v1/services/{service}/connections[/{peering}] into the
// parent, "services/{service}", and the peering, "" for the collection.
func splitPath(path string) (service, peering string) {
	service, peering, _ = strings.Cut(strings.TrimPrefix(path, "/v1/"), connectionsSegment)

	return service, strings.TrimSuffix(strings.TrimPrefix(peering, "/"), deleteVerb)
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request, service string) {
	network := r.URL.Query().Get("network")
	if network == "" {
		network = snprov.AllNetworks
	}

	writeJSON(w, http.StatusOK, map[string]any{"connections": h.sn.List(service, network)})
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request, service string) {
	var body connectionBody
	if !decodeBody(w, r, &body) {
		return
	}

	conn, err := h.sn.Connect(service, body.Network, body.ranges())
	h.writeConnection(w, conn, err)
}

func (h *Handler) patch(w http.ResponseWriter, r *http.Request, service, peering string) {
	var body connectionBody
	if !decodeBody(w, r, &body) {
		return
	}

	query := r.URL.Query()

	force, ok := parseForce(w, query)
	if !ok {
		return
	}

	var mask []string
	if m := query.Get("updateMask"); m != "" {
		mask = strings.Split(m, ",")
	}

	conn, err := h.sn.Update(service, peering, cmp.Or(body.Network, query.Get("network")), body.ranges(), mask, force)
	h.writeConnection(w, conn, err)
}

// parseForce reads the force query parameter, false when it is absent. It
// answers 400 and returns false when the value is not a boolean.
func parseForce(w http.ResponseWriter, query url.Values) (force, ok bool) {
	if !query.Has("force") {
		return false, true
	}

	force, err := strconv.ParseBool(query.Get("force"))
	if err != nil {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid",
			fmt.Sprintf("Invalid value at 'force' (TYPE_BOOL), %q", query.Get("force")))

		return false, false
	}

	return force, true
}

func (h *Handler) deleteConnection(w http.ResponseWriter, r *http.Request, service, peering string) {
	var body deleteConnectionBody
	if !decodeBody(w, r, &body) {
		return
	}

	h.disconnect(w, service, peering, cmp.Or(body.network(), r.URL.Query().Get("network")))
}

func (h *Handler) disconnect(w http.ResponseWriter, service, peering, network string) {
	if err := h.sn.Disconnect(service, peering, network); err != nil {
		writeProviderError(w, err)
		return
	}

	h.writeDoneOperation(w, opmeta.Empty())
}

// writeConnection answers a create or patch with the provider's result.
func (h *Handler) writeConnection(w http.ResponseWriter, conn snprov.Connection, err error) {
	if err != nil {
		writeProviderError(w, err)
		return
	}

	h.writeDoneOperation(w, opmeta.Response(conn, connectionTypeURL))
}

// writeProviderError answers with the provider's error. Google maps
// FAILED_PRECONDITION to HTTP 400, unlike the shared mapper.
func writeProviderError(w http.ResponseWriter, err error) {
	if cerrors.IsFailedPrecondition(err) {
		gcprest.WriteError(w, http.StatusBadRequest, "failedPrecondition", cerrors.Message(err))
		return
	}

	gcprest.WriteCErr(w, err)
}

// writeDoneOperation answers with an already-finished long-running operation
// carrying response, recorded under a unique name so a poll replays it.
func (h *Handler) writeDoneOperation(w http.ResponseWriter, response json.RawMessage) {
	name := "operations/sn-" + opmeta.NewID(time.Now())
	h.ops.Register(name, response)

	op := map[string]any{"name": name, "done": true}
	if response != nil {
		op["response"] = response
	}

	writeJSON(w, http.StatusOK, op)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, reason, message string) {
	gcprest.NoteError(w, "", message)
	writeJSON(w, status, map[string]any{
		"error": map[string]any{
			"code":    status,
			"message": message,
			"errors":  []map[string]string{{"reason": reason, "message": message}},
		},
	})
}
