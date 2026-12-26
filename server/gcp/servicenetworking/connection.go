package servicenetworking

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/gcp/opmeta"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	"github.com/stackshy/cloudemu/v2/services/servicenetworking/driver"
)

// network reads the network a request refers to. Callers pass it as a query
// parameter; "-" in the path means "whichever connections exist", which is how
// a teardown addresses a connection it did not record the name of.
func network(r *http.Request) string {
	if n := r.URL.Query().Get("network"); n != "" {
		return n
	}

	return driver.AllNetworks
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	conns, err := h.sn.ListConnections(r.Context(), network(r))
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"connections": conns})
}

// connectionBody is a Connection (create, patch) or a DeleteConnectionRequest.
type connectionBody struct {
	Network               string   `json:"network"`
	ConsumerNetwork       string   `json:"consumerNetwork"`
	ReservedPeeringRanges []string `json:"reservedPeeringRanges"`
}

func (h *Handler) upsert(w http.ResponseWriter, r *http.Request) {
	// Capped like every sibling handler. The decode stays tolerant, a
	// connection removal legitimately sends no body, but an unbounded read
	// is not the way to accept that.
	r.Body = http.MaxBytesReader(w, r.Body, gcprest.MaxBodyBytes)

	var body connectionBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		body = connectionBody{}
	}

	key := bodyNetwork(r, &body)

	if isDeleteConnection(r) {
		h.disconnect(w, r, key)
		return
	}

	apply := h.sn.UpdateConnection
	if r.Method == http.MethodPost {
		apply = h.sn.Connect
	}

	conn, err := apply(r.Context(), driver.ConnectionConfig{
		Service: serviceName(r), Network: key, ReservedPeeringRanges: body.ReservedPeeringRanges,
	})
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	response, err := gcprest.TypedAny(conn, connectionTypeURL)
	writeOp(w, r, response, err)
}

func (h *Handler) disconnect(w http.ResponseWriter, r *http.Request, network string) {
	err := h.sn.DeleteConnection(r.Context(), network)
	writeOp(w, r, opmeta.Empty(), err)
}

// isDeleteConnection reports a connections.deleteConnection call: a POST to a
// single connection, POST /v1/services/{s}/connections/{id}. Real clients send
// it without a verb, since the API maps it to POST /v1/{name=services/*/connections/*};
// a trailing :deleteConnection is accepted as an alias. A POST to the
// collection is a create and a PATCH is an update, whatever their body holds.
func isDeleteConnection(r *http.Request) bool {
	if r.Method != http.MethodPost {
		return false
	}

	i := strings.Index(r.URL.Path, connectionsSegment+"/")
	if i < 0 {
		return false
	}

	id := strings.TrimSuffix(r.URL.Path[i+len(connectionsSegment)+1:], deleteVerb)

	return id != "" && !strings.Contains(id, "/")
}

// bodyNetwork picks the network a create, patch or deleteConnection names: the
// body's network (a Connection) or consumerNetwork (a DeleteConnectionRequest),
// otherwise the network query parameter, so a later list filtered by that
// network finds the connection.
func bodyNetwork(r *http.Request, body *connectionBody) string {
	switch {
	case body.Network != "":
		return body.Network
	case body.ConsumerNetwork != "":
		return body.ConsumerNetwork
	default:
		return network(r)
	}
}

// serviceName is the {service} segment of the request path.
func serviceName(r *http.Request) string {
	service := strings.TrimPrefix(r.URL.Path, basePrefix)
	if i := strings.Index(service, "/"); i >= 0 {
		service = service[:i]
	}

	return service
}

func (h *Handler) remove(w http.ResponseWriter, r *http.Request) {
	// A delete has to name the network it targets. Treating an absent
	// parameter as "all of them" means a request with no query string destroys
	// every connection in the process, including ones belonging to networks
	// the caller has nothing to do with.
	n := r.URL.Query().Get("network")
	if n == "" || n == driver.AllNetworks {
		writeError(w, http.StatusBadRequest, "required",
			"the network query parameter is required to delete a connection")

		return
	}

	h.disconnect(w, r, n)
}
