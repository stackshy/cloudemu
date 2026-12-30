package servicenetworking

import (
	"cmp"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	"github.com/stackshy/cloudemu/v2/services/servicenetworking/driver"
)

// splitPath splits /v1/services/{service}/connections[/{peering}] into the
// service and the peering, "" for the collection.
func splitPath(path string) (service, peering string) {
	service, peering, _ = strings.Cut(strings.TrimPrefix(path, basePrefix), connectionsSegment)

	return service, strings.TrimSuffix(strings.TrimPrefix(peering, "/"), deleteVerb)
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request, service string) {
	conns, err := h.sn.ListServiceConnections(r.Context(), service, r.URL.Query().Get("network"))
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"connections": conns})
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request, service string) {
	var body connectionBody
	if !decodeBody(w, r, &body) {
		return
	}

	conn, err := h.sn.Connect(r.Context(), driver.ConnectionConfig{
		Service: service, Network: body.Network, ReservedPeeringRanges: body.ranges(),
	})
	writeConnection(w, r, conn, err)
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

	conn, err := h.sn.UpdateConnection(r.Context(), driver.ConnectionConfig{
		Service: service, Network: cmp.Or(body.Network, query.Get("network")),
		ReservedPeeringRanges: body.ranges(),
		Update:                &driver.UpdateOptions{Peering: peering, UpdateMask: mask, Force: force},
	})
	writeConnection(w, r, conn, err)
}

// parseForce reads the force query parameter, false when it is absent. It
// answers 400 and returns false when the value is not a boolean.
func parseForce(w http.ResponseWriter, query url.Values) (force, ok bool) {
	if !query.Has("force") {
		return false, true
	}

	force, err := strconv.ParseBool(query.Get("force"))
	if err != nil {
		gcprest.WriteCErr(w, cerrors.Newf(cerrors.InvalidArgument, "Invalid value at 'force' (TYPE_BOOL), %q", query.Get("force")))

		return false, false
	}

	return force, true
}

func (h *Handler) deleteConnection(w http.ResponseWriter, r *http.Request, service, peering string) {
	var body deleteConnectionBody
	if !decodeBody(w, r, &body) {
		return
	}

	h.disconnect(w, r, service, peering, cmp.Or(body.network(), r.URL.Query().Get("network")))
}

func (h *Handler) disconnect(w http.ResponseWriter, r *http.Request, service, peering, network string) {
	err := h.sn.DeleteServiceConnection(r.Context(), service, peering, network)
	writeOp(w, r, gcprest.EmptyAny(), err)
}

func writeConnection(w http.ResponseWriter, r *http.Request, conn *driver.Connection, err error) {
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	response, err := gcprest.TypedAny(conn, connectionTypeURL)
	writeOp(w, r, response, err)
}
