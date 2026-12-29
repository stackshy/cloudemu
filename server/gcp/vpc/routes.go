package vpc

import (
	"encoding/json"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcplist"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

// routeKind is the kind of every route body.
const routeKind = "compute#route"

// Routes are custom static routes on a VPC network, the record that sends a
// destination range to a next hop (gateway, IP, or instance). A caller
// building a network with an internet or NAT route creates one here, so
// without the collection the network step stops before egress works.
//

//nolint:gocritic,dupl // rp is a request-scoped value; CRUD route shape is duplicate-by-design across resource types
func (h *Handler) routeRoutes(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if rp.ResourceName == "" {
		switch r.Method {
		case http.MethodPost:
			h.insertRoute(w, r, rp)
		case http.MethodGet:
			h.listRoutes(w, r, rp)
		default:
			gcprest.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, gcprest.ReasonMethodNotAllowed, "method not allowed"))
		}

		return
	}

	if rp.Action != "" {
		gcprest.WriteCErr(w, cerrors.New(cerrors.NotFound, "unknown route action "+rp.Action))
		return
	}

	switch r.Method {
	case http.MethodGet:
		h.getRoute(w, r, rp)
	case http.MethodDelete:
		h.deleteRoute(w, r, rp)
	default:
		gcprest.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, gcprest.ReasonMethodNotAllowed, "method not allowed"))
	}
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) insertRoute(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if rp.Scope != gcprest.ScopeGlobal {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "routes are global"))
		return
	}

	var raw json.RawMessage
	if !gcprest.DecodeJSON(w, r, &raw) {
		return
	}

	name := rawName(raw)

	if err := h.gce.CheckNewRouteGCP(r.Context(), rp.Project, raw); err != nil {
		writeNetError(w, err)
		return
	}

	if err := h.routes.put(r.Context(), rp.Project, gcprest.ScopeGlobal, name, enrichRoute(raw, rp, hostOf(r), name)); err != nil {
		writeNetError(w, err)
		return
	}

	gcprest.WriteComputeOperation(w, r, hostOf(r))
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) getRoute(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	body, err := h.routes.get(r.Context(), rp.Project, gcprest.ScopeGlobal, rp.ResourceName)
	if err != nil {
		if sr, found := h.findSystemRoute(r.Context(), rp, hostOf(r)); found && cerrors.IsNotFound(err) {
			gcprest.WriteJSON(w, http.StatusOK, sr.body)
			return
		}

		writeLookupError(w, err, kindRoute, rp.ResourceName)

		return
	}

	gcprest.WriteJSON(w, http.StatusOK, body)
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) listRoutes(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	all, err := h.allRoutes(r.Context(), rp, hostOf(r))
	if err != nil {
		writeNetError(w, err)
		return
	}

	page, next, ok := gcplist.FilterPage(w, r, all, rawName)
	if !ok {
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, rawListResponse{
		Kind:          "compute#routeList",
		ID:            "projects/" + rp.Project + "/global/routes",
		Items:         page,
		NextPageToken: next,
		SelfLink:      gcprest.SelfLink(hostOf(r), rp.Project, gcprest.ScopeGlobal, "", resourceRoutes, ""),
	})
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) deleteRoute(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if err := h.routes.delete(r.Context(), rp.Project, gcprest.ScopeGlobal, rp.ResourceName); err != nil {
		if sr, found := h.findSystemRoute(r.Context(), rp, hostOf(r)); found {
			h.deleteSystemRoute(w, r, rp, sr)
			return
		}

		gcprest.WriteCErr(w, cerrors.New(cerrors.NotFound, "route "+rp.ResourceName+" not found"))

		return
	}

	gcprest.WriteComputeOperation(w, r, hostOf(r))
}

// enrichRoute stamps the server-assigned fields (kind, id, selfLink,
// creationTimestamp) onto a route while preserving the caller's routing spec
// (destRange, priority). It also normalizes the reference fields (network and
// the global next-hop references) to fully-qualified self-link URLs, matching
// real GCP's read shape so a caller (Terraform google_compute_route) that sends
// a relative "global/networks/default" doesn't read back a value that never
// stops diffing against the API's absolute self-link. Without this a Get returns
// the caller's raw relative reference verbatim.
//
//nolint:gocritic // rp is a request-scoped value
func enrichRoute(raw json.RawMessage, rp gcprest.ResourcePath, host, name string) json.RawMessage {
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil || body == nil {
		return raw
	}

	body["kind"] = routeKind
	body["id"] = numericID(rp.Project + "/routes/" + name)
	body["selfLink"] = gcprest.SelfLink(host, rp.Project, gcprest.ScopeGlobal, "", resourceRoutes, name)

	qualifyGlobalRef(body, "network", host, rp.Project, "networks")
	qualifyGlobalRef(body, "nextHopNetwork", host, rp.Project, "networks")
	qualifyGlobalRef(body, "nextHopGateway", host, rp.Project, "gateways")
	qualifyTunnelRef(body, host, rp.Project)

	enriched, err := json.Marshal(body)
	if err != nil {
		return raw
	}

	return enriched
}

// qualifyGlobalRef rewrites body[field], when present and non-empty, to a
// fully-qualified global self-link under collection (e.g. networks, gateways),
// preserving only the trailing name segment of whatever reference the caller
// supplied (bare name, relative path, or absolute URL). A field that is absent
// or not a string is left untouched.
func qualifyGlobalRef(body map[string]any, field, host, project, collection string) {
	raw, ok := body[field].(string)
	if !ok || raw == "" {
		return
	}

	body[field] = gcprest.SelfLink(host, project, gcprest.ScopeGlobal, "", collection, lastSegment(raw))
}

// qualifyTunnelRef expands a partial nextHopVpnTunnel reference into its self
// link.
func qualifyTunnelRef(body map[string]any, host, project string) {
	const field = "nextHopVpnTunnel"

	ref, _ := body[field].(string)

	switch {
	case strings.HasPrefix(ref, "regions/"):
		body[field] = host + gcprest.BasePrefix + "projects/" + project + "/" + ref
	case strings.HasPrefix(ref, "projects/"):
		body[field] = host + gcprest.BasePrefix + ref
	}
}
