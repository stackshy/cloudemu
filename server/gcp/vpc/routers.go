package vpc

import (
	"encoding/json"
	"net/http"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcplist"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

// Cloud Routers carry the NAT configuration that gives instances on a private
// subnet outbound access. A caller building a private network creates the
// router, then patches NAT onto it, so without this the network step stops
// after the subnets exist and before anything on them can reach out.
// routeRoutersAggregated serves aggregated/routers.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) routeRoutersAggregated(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if r.Method != http.MethodGet {
		gcprest.WriteError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
		return
	}

	h.aggregatedListRouters(w, r, rp)
}

//nolint:gocritic // rp is a request-scoped value; CRUD route shape is duplicate-by-design across resource types
func (h *Handler) routeRouters(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if rp.Scope == gcprest.ScopeAggregated {
		h.routeRoutersAggregated(w, r, rp)
		return
	}

	if rp.ResourceName == "" {
		switch r.Method {
		case http.MethodPost:
			h.insertRouter(w, r, rp)
		case http.MethodGet:
			h.listRouters(w, r, rp)
		default:
			gcprest.WriteError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
		}

		return
	}

	if rp.Action != "" {
		h.routerReadAction(w, r, rp)
		return
	}

	switch r.Method {
	case http.MethodGet:
		h.getRouter(w, r, rp)
	case http.MethodPatch:
		h.patchRouter(w, r, rp)
	case http.MethodPut:
		h.updateRouter(w, r, rp)
	case http.MethodDelete:
		h.deleteRouter(w, r, rp)
	default:
		gcprest.WriteError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
	}
}

// ASNs a Cloud Router can use: the RFC 6996 private ranges, and the one public
// ASN Google reserves for Partner Interconnect.
const (
	minPrivateASN16        = 64512
	maxPrivateASN16        = 65534
	minPrivateASN32        = 4200000000
	maxPrivateASN32        = 4294967294
	partnerInterconnectASN = 16550
)

const (
	natIPAllocateAuto   = "AUTO_ONLY"
	natIPAllocateManual = "MANUAL_ONLY"
)

// routerBody is the slice of a router this handler needs to read. Everything
// the caller sends is stored verbatim and echoed back, so a caller that patches
// an unmodelled field still reads it.
type routerBody struct {
	Name string `json:"name"`
	Bgp  struct {
		Asn json.Number `json:"asn"`
	} `json:"bgp"`
	Nats []struct {
		NatIPAllocateOption string `json:"natIpAllocateOption"`
	} `json:"nats"`
}

// checkRouterFields validates the router fields that need no lookup: the BGP
// ASN and the NAT IP allocation option of each NAT gateway.
func checkRouterFields(w http.ResponseWriter, req *routerBody) bool {
	if asn := req.Bgp.Asn.String(); asn != "" && !validRouterASN(asn) {
		writeInvalidField(w, "resource.bgp.asn", asn,
			"Must be a private ASN (64512-65534 or 4200000000-4294967294) or 16550.")

		return false
	}

	for i := range req.Nats {
		switch opt := req.Nats[i].NatIPAllocateOption; opt {
		case "", natIPAllocateAuto, natIPAllocateManual:
		default:
			writeInvalidField(w, "resource.nats["+strconv.Itoa(i)+"].natIpAllocateOption", opt,
				"Must be AUTO_ONLY or MANUAL_ONLY.")

			return false
		}
	}

	return true
}

// validRouterASN reports whether s is an ASN a Cloud Router can use.
func validRouterASN(s string) bool {
	asn, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return false
	}

	return asn == partnerInterconnectASN ||
		(asn >= minPrivateASN16 && asn <= maxPrivateASN16) ||
		(asn >= minPrivateASN32 && asn <= maxPrivateASN32)
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) insertRouter(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	body, req, ok := decodeRouter(w, r)
	if !ok {
		return
	}

	if !checkResourceName(w, req.Name) || !checkRouterFields(w, &req) || !h.checkRouterNetwork(w, r, body) {
		return
	}

	if _, exists := h.routers.get(rp.Project, rp.ScopeName, req.Name); exists {
		gcprest.WriteError(w, http.StatusConflict, "alreadyExists",
			"router "+req.Name+" already exists")

		return
	}

	if err := h.routers.put(rp.Project, rp.ScopeName, req.Name,
		enrichRouter(body, rp, hostOf(r), req.Name, nil)); err != nil {
		writeNetError(w, err, false)
		return
	}

	op := h.ops.RecordDone(hostOf(r), rp.Project, gcprest.ScopeRegions, rp.ScopeName,
		resourceRouters, req.Name, "insert")

	gcprest.WriteJSON(w, http.StatusOK, op)
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) getRouter(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	body, ok := h.routers.get(rp.Project, rp.ScopeName, rp.ResourceName)
	if !ok {
		gcprest.WriteError(w, http.StatusNotFound, "notFound",
			"router "+rp.ResourceName+" not found")

		return
	}

	gcprest.WriteJSON(w, http.StatusOK, body)
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) listRouters(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	page, next, ok := gcplist.FilterPage(w, r, h.routers.list(rp.Project, rp.ScopeName), rawName)
	if !ok {
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, rawListResponse{
		Kind:          "compute#routerList",
		ID:            "projects/" + rp.Project + "/regions/" + rp.ScopeName + "/routers",
		Items:         page,
		NextPageToken: next,
		SelfLink:      gcprest.SelfLink(hostOf(r), rp.Project, gcprest.ScopeRegions, rp.ScopeName, "routers", ""),
	})
}

// patchRouter merges the patch into the stored router, matching real Compute's
// field-level PATCH semantics.
//
// Terraform's google_compute_router_nat adds NAT with a partial patch that
// carries only {nats:[...]} (no name, network, or bgp), so replacing the
// stored body would drop those and make the next google_compute_router read
// diff (a forced replacement). Merging top-level fields, patch wins, keeps the
// router's other settings while the caller's nats array replaces the old one.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) patchRouter(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	prior, ok := h.routers.get(rp.Project, rp.ScopeName, rp.ResourceName)
	if !ok {
		gcprest.WriteError(w, http.StatusNotFound, "notFound",
			"router "+rp.ResourceName+" not found")

		return
	}

	body, req, ok := decodeRouter(w, r)
	if !ok || !checkRouterFields(w, &req) {
		return
	}

	merged := mergeRouterPatch(prior, body)
	if !checkRouterNetworkUnchanged(w, rp.Project, prior, merged) {
		return
	}

	if err := h.routers.put(rp.Project, rp.ScopeName, rp.ResourceName,
		enrichRouter(merged, rp, hostOf(r), rp.ResourceName, prior)); err != nil {
		writeNetError(w, err, false)
		return
	}

	op := h.ops.RecordDone(hostOf(r), rp.Project, gcprest.ScopeRegions, rp.ScopeName,
		resourceRouters, rp.ResourceName, "patch")

	gcprest.WriteJSON(w, http.StatusOK, op)
}

// updateRouter serves routers.update (PUT): the body replaces the stored
// router, so a field it omits is cleared. The creation timestamp survives.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) updateRouter(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	prior, ok := h.routers.get(rp.Project, rp.ScopeName, rp.ResourceName)
	if !ok {
		gcprest.WriteError(w, http.StatusNotFound, "notFound", "router "+rp.ResourceName+" not found")
		return
	}

	body, req, ok := decodeRouter(w, r)
	if !ok || !checkRouterFields(w, &req) || !checkRouterNetworkUnchanged(w, rp.Project, prior, body) {
		return
	}

	if err := h.routers.put(rp.Project, rp.ScopeName, rp.ResourceName,
		enrichRouter(body, rp, hostOf(r), rp.ResourceName, prior)); err != nil {
		writeNetError(w, err, false)
		return
	}

	op := h.ops.RecordDone(hostOf(r), rp.Project, gcprest.ScopeRegions, rp.ScopeName,
		resourceRouters, rp.ResourceName, "update")

	gcprest.WriteJSON(w, http.StatusOK, op)
}

// checkRouterNetwork requires the router's network and that it exists.
func (h *Handler) checkRouterNetwork(w http.ResponseWriter, r *http.Request, body json.RawMessage) bool {
	network, ok := requiredRouterNetwork(w, body)
	if !ok {
		return false
	}

	if _, err := resolveNetwork(r.Context(), h.net, network); err != nil {
		gcprest.WriteCErr(w, err)
		return false
	}

	return true
}

// checkRouterNetworkUnchanged rejects a patch or update whose resulting router
// has no network or a different one: a router stays on the network it was
// created on.
func checkRouterNetworkUnchanged(w http.ResponseWriter, project string, prior, next json.RawMessage) bool {
	requested, ok := requiredRouterNetwork(w, next)
	if !ok {
		return false
	}

	current := routerNetwork(prior)
	if lastSegment(requested) == lastSegment(current) &&
		refProject(requested, project) == refProject(current, project) {
		return true
	}

	writeInvalidField(w, "resource.network", requested, "The network of a router cannot be changed.")

	return false
}

// requiredRouterNetwork returns the network of a router body, or answers 400
// when it names none.
func requiredRouterNetwork(w http.ResponseWriter, body json.RawMessage) (string, bool) {
	network := routerNetwork(body)
	if network == "" {
		gcprest.WriteError(w, http.StatusBadRequest, "required", "Required field 'resource.network' not specified")
	}

	return network, network != ""
}

// routerNetwork returns the network reference of a router body, or "".
func routerNetwork(body json.RawMessage) string {
	var b struct {
		Network string `json:"network"`
	}

	_ = json.Unmarshal(body, &b)

	return b.Network
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) deleteRouter(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if err := h.routers.delete(rp.Project, rp.ScopeName, rp.ResourceName); err != nil {
		if cerrors.IsNotFound(err) {
			gcprest.WriteError(w, http.StatusNotFound, "notFound",
				"router "+rp.ResourceName+" not found")

			return
		}

		writeNetError(w, err, true)

		return
	}

	op := h.ops.RecordDone(hostOf(r), rp.Project, gcprest.ScopeRegions, rp.ScopeName,
		resourceRouters, rp.ResourceName, "delete")

	gcprest.WriteJSON(w, http.StatusOK, op)
}

// NAT idle-timeout defaults real Compute stamps on every nat block that omits
// them. A caller (Terraform's google_compute_router_nat, gcloud) reads these
// back, so filling them is what stops a create from perpetually diffing against
// an empty read.
const (
	natUDPIdleTimeoutDefault            = 30
	natTCPEstablishedIdleTimeoutDefault = 1200
	natTCPTransitoryIdleTimeoutDefault  = 30
	natICMPIdleTimeoutDefault           = 30
)

// mergeRouterPatch overlays the caller's patch onto the prior stored body at
// the top level (patch fields win), reproducing real Compute's partial-PATCH
// merge so a patch that omits a field leaves the stored value intact. A nats or
// bgp block in the patch replaces the prior one wholesale, matching the API. If
// either side is unparseable the patch is returned unchanged (replace).
func mergeRouterPatch(prior, patch json.RawMessage) json.RawMessage {
	var base, over map[string]any
	if err := json.Unmarshal(prior, &base); err != nil || base == nil {
		return patch
	}

	if err := json.Unmarshal(patch, &over); err != nil || over == nil {
		return patch
	}

	for k, v := range over {
		base[k] = v
	}

	merged, err := json.Marshal(base)
	if err != nil {
		return patch
	}

	return merged
}

// enrichRouter stamps the server-assigned fields (kind, id, selfLink, region,
// creationTimestamp) real Compute returns on a router, and fills the NAT
// idle-timeout defaults on each nat block, while preserving everything the
// caller sent (bgp, nats, interfaces). Without selfLink a Get returns a body
// the Terraform google_compute_router provider dereferences unconditionally,
// crashing its Read; without the timeout defaults a google_compute_router_nat
// create never stops diffing. On patch, prior carries the stored body so the
// original creationTimestamp survives a read-modify-write (adding a NAT).
//
//nolint:gocritic // rp is a request-scoped value
func enrichRouter(raw json.RawMessage, rp gcprest.ResourcePath, host, name string, prior json.RawMessage) json.RawMessage {
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil || body == nil {
		return raw
	}

	body["kind"] = "compute#router"
	body["id"] = numericID(rp.Project + "/" + rp.ScopeName + "/routers/" + name)
	body["selfLink"] = gcprest.SelfLink(host, rp.Project, gcprest.ScopeRegions, rp.ScopeName, resourceRouters, name)
	body["region"] = host + "/compute/v1/projects/" + rp.Project + "/regions/" + rp.ScopeName
	body["creationTimestamp"] = routerCreationTimestamp(body, prior)

	qualifyGlobalRef(body, "network", host, rp.Project, "networks")
	applyNatDefaults(body)
	dropNullElements(body)

	enriched, err := json.Marshal(body)
	if err != nil {
		return raw
	}

	return enriched
}

// dropNullElements removes null entries from every list in v. Terraform sends
// md5AuthenticationKeys as [null] once a BGP peer's key is gone; Compute does
// not store a null list entry, and serving one back crashes the provider.
func dropNullElements(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, c := range t {
			t[k] = dropNullElements(c)
		}
	case []any:
		out := t[:0]

		for _, c := range t {
			if c != nil {
				out = append(out, dropNullElements(c))
			}
		}

		return out
	}

	return v
}

// routerCreationTimestamp keeps the creationTimestamp stable across a patch:
// the caller's read-modify-write echoes the value we returned, and any stored
// prior wins over it, so only a first insert stamps a fresh time.
func routerCreationTimestamp(body map[string]any, prior json.RawMessage) string {
	if prior != nil {
		var p map[string]any
		if err := json.Unmarshal(prior, &p); err == nil {
			if ts, ok := p["creationTimestamp"].(string); ok && ts != "" {
				return ts
			}
		}
	}

	if ts, ok := body["creationTimestamp"].(string); ok && ts != "" {
		return ts
	}

	return nowRFC3339()
}

// applyNatDefaults fills the idle-timeout fields real Compute defaults on each
// nat block that omits them, leaving any caller-supplied value untouched.
func applyNatDefaults(body map[string]any) {
	nats, ok := body["nats"].([]any)
	if !ok {
		return
	}

	for _, n := range nats {
		nat, ok := n.(map[string]any)
		if !ok {
			continue
		}

		setDefaultInt(nat, "udpIdleTimeoutSec", natUDPIdleTimeoutDefault)
		setDefaultInt(nat, "tcpEstablishedIdleTimeoutSec", natTCPEstablishedIdleTimeoutDefault)
		setDefaultInt(nat, "tcpTransitoryIdleTimeoutSec", natTCPTransitoryIdleTimeoutDefault)
		setDefaultInt(nat, "icmpIdleTimeoutSec", natICMPIdleTimeoutDefault)
	}
}

// natGateway holds the fields of a router's nat block that name subnetworks.
type natGateway struct {
	Subnetworks      []natSubnetwork `json:"subnetworks"`
	Nat64Subnetworks []natSubnetwork `json:"nat64Subnetworks"`
	Rules            []struct {
		Action struct {
			SourceNatActiveRanges []string `json:"sourceNatActiveRanges"`
			SourceNatDrainRanges  []string `json:"sourceNatDrainRanges"`
		} `json:"action"`
	} `json:"rules"`
}

type natSubnetwork struct {
	Name string `json:"name"`
}

// subnetRefs returns every subnetwork reference of the gateway: those it
// translates and, for Private NAT, those its rules take NAT addresses from.
func (n *natGateway) subnetRefs() []string {
	refs := make([]string, 0, len(n.Subnetworks))

	for _, s := range n.Subnetworks {
		refs = append(refs, s.Name)
	}

	for _, s := range n.Nat64Subnetworks {
		refs = append(refs, s.Name)
	}

	for i := range n.Rules {
		refs = append(refs, n.Rules[i].Action.SourceNatActiveRanges...)
		refs = append(refs, n.Rules[i].Action.SourceNatDrainRanges...)
	}

	return refs
}

// natRouterOfSubnet returns the name of the first router with a Cloud NAT
// gateway that names the subnetwork, or "". A gateway open to all subnetworks
// names none, so it holds none back. Only the subnetwork's own project is
// scanned: a router lives in the project of its network.
func (h *Handler) natRouterOfSubnet(project, name, region string) string {
	for _, raw := range h.routers.list(project, region) {
		var router struct {
			Name string       `json:"name"`
			Nats []natGateway `json:"nats"`
		}

		if json.Unmarshal(raw, &router) != nil {
			continue
		}

		for i := range router.Nats {
			for _, ref := range router.Nats[i].subnetRefs() {
				if subnetRefMatches(ref, name, region) && refProject(ref, project) == project {
					return router.Name
				}
			}
		}
	}

	return ""
}

// setDefaultInt assigns v to m[key] only when the key is absent or holds the
// zero value, so a caller that sent an explicit timeout keeps it.
func setDefaultInt(m map[string]any, key string, v int) {
	switch cur := m[key].(type) {
	case nil:
		m[key] = v
	case float64:
		if cur == 0 {
			m[key] = v
		}
	}
}

// decodeRouter reads the request body once, returning both the raw bytes to
// store and the fields this handler acts on.
func decodeRouter(w http.ResponseWriter, r *http.Request) (json.RawMessage, routerBody, bool) {
	var raw json.RawMessage
	if !gcprest.DecodeJSON(w, r, &raw) {
		return nil, routerBody{}, false
	}

	var parsed routerBody
	if err := json.Unmarshal(raw, &parsed); err != nil {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "malformed body")

		return nil, routerBody{}, false
	}

	return raw, parsed, true
}
