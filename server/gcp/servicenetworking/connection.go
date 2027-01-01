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

// collectionParts counts the segments of {service}/connections.
const collectionParts = 2

// splitPath reads /v1/services/{service}/connections[/{peering}], with peering
// "" for the collection. deleteAlias reports the deleteVerb suffix on a single
// connection. ok is false for a path of any other shape.
func splitPath(path string) (service, peering string, deleteAlias, ok bool) {
	parts := strings.Split(strings.TrimPrefix(path, basePrefix), "/")
	if len(parts) < collectionParts || parts[0] == "" || "/"+parts[1] != connectionsSegment {
		return "", "", false, false
	}

	switch len(parts) {
	case collectionParts:
		return parts[0], "", false, true
	case collectionParts + 1:
		peering, deleteAlias = strings.CutSuffix(parts[2], deleteVerb)

		return parts[0], peering, deleteAlias, peering != ""
	default:
		return "", "", false, false
	}
}

// supported checks the path for each operation. The collection only supports
// list and create. The deleteVerb alias only deletes a single connection.
func supported(method, peering string, deleteAlias bool) bool {
	if deleteAlias {
		return method == http.MethodPost || method == http.MethodDelete
	}

	switch method {
	case http.MethodGet:
		return peering == ""
	case http.MethodPatch, http.MethodPut, http.MethodDelete:
		return peering != ""
	default:
		return true // POST serves both paths. ServeHTTP handles unknown methods.
	}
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
