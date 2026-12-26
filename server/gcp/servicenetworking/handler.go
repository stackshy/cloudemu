// Package servicenetworking implements the GCP Service Networking REST API
// (servicenetworking.googleapis.com).
//
// Private services access is how a VPC reaches Google-managed services over
// internal addresses, a managed database peered into the caller's network,
// for instance. A caller sets a connection up while building the network and
// removes it while tearing the network down, so an unimplemented API blocks
// the teardown rather than just the feature.
//
// The connections live behind the Service Networking driver, keyed by consumer
// network; this handler only translates the protocol.
package servicenetworking

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/services/servicenetworking/driver"
)

// basePrefix identifies a Service Networking request.
const basePrefix = "/v1/services/"

// connectionsSegment is the sub-collection this handler serves.
const connectionsSegment = "/connections"

// deleteVerb is an accepted alias suffix on a deleteConnection call.
const deleteVerb = ":deleteConnection"

// Handler serves the Service Networking REST surface.
type Handler struct{ sn driver.ServiceNetworking }

// New returns a Service Networking handler over sn.
func New(sn driver.ServiceNetworking) *Handler { return &Handler{sn: sn} }

// serviceLabel is the googleapis host label of the API.
const serviceLabel = "servicenetworking"

// Matches reports whether the handler serves r.
func (h *Handler) Matches(r *http.Request) bool {
	return h.claims(r)
}

// claims accepts /v1/services/{service}/connections... requests.
func (*Handler) claims(r *http.Request) bool {
	return strings.HasPrefix(r.URL.Path, basePrefix) &&
		strings.Contains(r.URL.Path, connectionsSegment)
}

// Routes declares the connections of a service producer.
func (h *Handler) Routes() []server.Route {
	return []server.Route{{Service: serviceLabel, Match: server.Match{PathPrefix: basePrefix}, Owns: h.claims}}
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		h.list(w, r)
	case http.MethodPost, http.MethodPatch, http.MethodPut:
		h.upsert(w, r)
	case http.MethodDelete:
		h.remove(w, r)
	default:
		writeError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, reason, message string) {
	wire.NoteError(w, "", message)
	writeJSON(w, status, map[string]any{
		"error": map[string]any{
			"code":    status,
			"message": message,
			"errors":  []map[string]string{{"reason": reason, "message": message}},
		},
	})
}
