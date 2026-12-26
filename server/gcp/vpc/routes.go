package vpc

import (
	"encoding/json"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	"github.com/stackshy/cloudemu/v2/server/wire/gcplist"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// routeKind is the kind of every route body.
const routeKind = "compute#route"

// staticRouteType is the routeType of the default internet route and of every
// route a caller creates.
const staticRouteType = "STATIC"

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
			gcprest.WriteError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
		}

		return
	}

	if rp.Action != "" {
		gcprest.WriteError(w, http.StatusNotFound, "notFound", "unknown route action "+rp.Action)
		return
	}

	switch r.Method {
	case http.MethodGet:
		h.getRoute(w, r, rp)
	case http.MethodDelete:
		h.deleteRoute(w, r, rp)
	default:
		gcprest.WriteError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
	}
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) insertRoute(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if rp.Scope != gcprest.ScopeGlobal {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "routes are global")
		return
	}

	var raw json.RawMessage
	if !gcprest.DecodeJSON(w, r, &raw) {
		return
	}

	name := rawName(raw)
	if !checkResourceName(w, name) || !h.checkRouteBody(w, r, raw) {
		return
	}

	if _, exists := h.routes.get(rp.Project, gcprest.ScopeGlobal, name); exists {
		gcprest.WriteError(w, http.StatusConflict, "alreadyExists", "route "+name+" already exists")
		return
	}

	if err := h.routes.put(rp.Project, gcprest.ScopeGlobal, name, enrichRoute(raw, rp, hostOf(r), name)); err != nil {
		writeNetError(w, err, false)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, h.ops.RecordDone(hostOf(r), rp.Project,
		gcprest.ScopeGlobal, "", resourceRoutes, name, "insert"))
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) getRoute(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	body, ok := h.routes.get(rp.Project, gcprest.ScopeGlobal, rp.ResourceName)
	if !ok {
		if sr, found := h.findSystemRoute(r.Context(), rp, hostOf(r)); found {
			gcprest.WriteJSON(w, http.StatusOK, sr.body)
			return
		}

		gcprest.WriteError(w, http.StatusNotFound, "notFound", "route "+rp.ResourceName+" not found")

		return
	}

	gcprest.WriteJSON(w, http.StatusOK, body)
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) listRoutes(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	page, next, ok := gcplist.FilterPage(w, r, h.allRoutes(r.Context(), rp, hostOf(r)), rawName)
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
	if err := h.routes.delete(rp.Project, gcprest.ScopeGlobal, rp.ResourceName); err != nil {
		if sr, found := h.findSystemRoute(r.Context(), rp, hostOf(r)); found {
			h.deleteSystemRoute(w, r, rp, sr)
			return
		}

		gcprest.WriteError(w, http.StatusNotFound, "notFound", "route "+rp.ResourceName+" not found")

		return
	}

	gcprest.WriteJSON(w, http.StatusOK, h.ops.RecordDone(hostOf(r), rp.Project,
		gcprest.ScopeGlobal, "", resourceRoutes, rp.ResourceName, "delete"))
}

// enrichRoute stamps the server-assigned fields (kind, id, selfLink,
// creationTimestamp, routeType) onto a route while preserving the caller's
// routing spec (destRange, priority). An omitted priority gets the default. It also normalizes the reference fields (network and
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
	body["creationTimestamp"] = nowRFC3339()
	body["routeType"] = staticRouteType

	if body["priority"] == nil {
		body["priority"] = defaultRoutePriority
	}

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

// routeBody is the part of a route insert body the validation reads.
type routeBody struct {
	Network         string `json:"network"`
	DestRange       string `json:"destRange"`
	Priority        *int   `json:"priority"`
	NextHopInstance string `json:"nextHopInstance"`
	NextHopIP       string `json:"nextHopIp"`
	NextHopGateway  string `json:"nextHopGateway"`
	NextHopVPN      string `json:"nextHopVpnTunnel"`
	NextHopILB      string `json:"nextHopIlb"`
}

// checkRouteBody applies the checks compute runs on routes.insert: a valid
// destRange, a priority in range, exactly one next hop, an existing network
// and, for nextHopInstance, an existing instance.
func (h *Handler) checkRouteBody(w http.ResponseWriter, r *http.Request, raw json.RawMessage) bool {
	var b routeBody
	if err := json.Unmarshal(raw, &b); err != nil {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "malformed route body")
		return false
	}

	if !checkRouteFields(w, &b) {
		return false
	}

	if b.Network == "" {
		gcprest.WriteError(w, http.StatusBadRequest, "required", "Required field 'resource.network' not specified")
		return false
	}

	if _, err := resolveNetwork(r.Context(), h.net, b.Network); err != nil {
		gcprest.WriteCErr(w, err)
		return false
	}

	if !h.checkNextHopTunnel(w, r, b.NextHopVPN) {
		return false
	}

	return h.checkNextHopInstance(w, r, b.NextHopInstance)
}

// checkRouteFields validates the route fields that need no lookup: destRange,
// priority, the single next hop, and its IP address or gateway.
func checkRouteFields(w http.ResponseWriter, b *routeBody) bool {
	if _, ok := parseCIDR(b.DestRange); !ok {
		writeInvalidField(w, "resource.destRange", b.DestRange,
			"Must be an IPv4 or IPv6 CIDR range that starts at its network address.")

		return false
	}

	if b.Priority != nil && (*b.Priority < 0 || *b.Priority > maxRoutePriority) {
		writeInvalidField(w, "resource.priority", strconv.Itoa(*b.Priority), "Must be between 0 and 65535.")
		return false
	}

	hops := 0

	for _, v := range []string{b.NextHopInstance, b.NextHopIP, b.NextHopGateway, b.NextHopVPN, b.NextHopILB} {
		if v != "" {
			hops++
		}
	}

	if hops != 1 {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid",
			"Exactly one of nextHopInstance, nextHopIp, nextHopVpnTunnel, nextHopGateway or nextHopIlb must be specified.")

		return false
	}

	if b.NextHopIP != "" && net.ParseIP(b.NextHopIP) == nil {
		writeInvalidField(w, "resource.nextHopIp", b.NextHopIP, "Invalid IP address.")
		return false
	}

	if b.NextHopGateway != "" && !isInternetGatewayRef(b.NextHopGateway) {
		writeInvalidField(w, "resource.nextHopGateway", b.NextHopGateway,
			"The only supported gateway is "+defaultInternetGateway+".")

		return false
	}

	return true
}

// isInternetGatewayRef reports whether ref names the default internet gateway,
// by bare name or by partial or full URL.
func isInternetGatewayRef(ref string) bool {
	const partial = "global/gateways/" + defaultInternetGateway

	return ref == defaultInternetGateway || ref == partial || strings.HasSuffix(ref, "/"+partial)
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

// checkNextHopTunnel answers 404 when the VPN tunnel a route points at does
// not exist.
func (h *Handler) checkNextHopTunnel(w http.ResponseWriter, r *http.Request, ref string) bool {
	if ref == "" || h.netRes == nil {
		return true
	}

	region, name := subnetRefParts(ref, "")

	_, err := h.netRes.GetGCPNetResource(r.Context(), netdriver.GCPNetKey{
		Collection: netdriver.GCPColVPNTunnels, Project: refProject(ref, projectctx.ProjectOr(r.Context(), "")),
		Scope: region, Name: name,
	})
	if err != nil {
		writeNetError(w, err, false)
		return false
	}

	return true
}

// checkNextHopInstance answers 404 when the instance a route points at does not
// exist. Without a compute driver wired the reference cannot be checked.
func (h *Handler) checkNextHopInstance(w http.ResponseWriter, r *http.Request, ref string) bool {
	if ref == "" || h.compute == nil {
		return true
	}

	instances, err := h.compute.DescribeInstances(projectctx.AllProjects(r.Context()), nil, nil)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return false
	}

	name := lastSegment(ref)
	zone := zoneOfRef(ref)

	for i := range instances {
		if tagOr(instances[i].Tags, instNameTag, instances[i].ID) == name &&
			(zone == "" || tagOr(instances[i].Tags, instZoneTag, "") == zone) {
			return true
		}
	}

	gcprest.WriteError(w, http.StatusNotFound, "notFound", "The resource '"+relativeRef(ref)+"' was not found")

	return false
}

// zoneOfRef extracts the zone of a ".../zones/{z}/instances/{n}" reference.
func zoneOfRef(ref string) string {
	parts := strings.Split(ref, "/")
	for i := 0; i+1 < len(parts); i++ {
		if parts[i] == "zones" {
			return parts[i+1]
		}
	}

	return ""
}

// relativeRef trims a self-link to its "projects/..." form.
func relativeRef(ref string) string {
	if i := strings.Index(ref, "projects/"); i >= 0 {
		return ref[i:]
	}

	return ref
}
