package vpc

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"

	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	"github.com/stackshy/cloudemu/v2/server/wire/gcplist"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

const (
	getEffectiveFirewallsAction = "getEffectiveFirewalls"
	listPeeringRoutesAction     = "listPeeringRoutes"
	switchToCustomModeAction    = "switchToCustomMode"

	directionIncoming = "INCOMING"
	directionOutgoing = "OUTGOING"

	peeringRouteSubnet = "SUBNET_PEERING_ROUTE"
)

// networkReadActions maps the GET actions of a network to their handlers.
func (h *Handler) networkReadAction(action string) func(http.ResponseWriter, *http.Request, gcprest.ResourcePath) {
	switch action {
	case getEffectiveFirewallsAction:
		return h.getEffectiveFirewalls
	case listPeeringRoutesAction:
		return h.listPeeringRoutes
	}

	return nil
}

type effectiveFirewallsResponse struct {
	Firewalls        []firewallResponse `json:"firewalls"`
	FirewallPolicies []json.RawMessage  `json:"firewallPolicys,omitempty"`
}

// getEffectiveFirewalls serves networks.getEffectiveFirewalls: the classic
// firewall rules whose network is this one, ordered by priority, and the
// global network firewall policy associated with it.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) getEffectiveFirewalls(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	h.writeEffectiveFirewalls(w, r, rp, "")
}

// writeEffectiveFirewalls answers for the network named rp.ResourceName,
// adding the network firewall policies of region when set.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) writeEffectiveFirewalls(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath, region string) {
	if _, err := findNetByName(r.Context(), h.net, rp.ResourceName); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	infos, err := h.net.DescribeSecurityGroups(r.Context(), nil)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	host := hostOf(r)
	out := make([]firewallResponse, 0, len(infos))

	for i := range infos {
		scope := rp
		scope.ResourceName = tagOr(infos[i].Tags, firewallNameTag, infos[i].ID)

		fw := toFirewallResponse(&infos[i], scope, host)
		if lastSegment(fw.Network) == rp.ResourceName {
			out = append(out, fw)
		}
	}

	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Priority != out[j].Priority {
			return out[i].Priority < out[j].Priority
		}

		return out[i].Name < out[j].Name
	})

	policies, err := h.effectivePolicies(r, rp, region)
	if err != nil {
		writeNetError(w, err, false)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, effectiveFirewallsResponse{Firewalls: out, FirewallPolicies: policies})
}

// effectivePolicies returns the network firewall policies of the network with
// references expanded.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) effectivePolicies(r *http.Request, rp gcprest.ResourcePath, region string) ([]json.RawMessage, error) {
	if h.netRes == nil {
		return nil, nil
	}

	path := "projects/" + rp.Project + "/global/networks/" + rp.ResourceName

	policies, err := h.netRes.GCPEffectivePolicies(r.Context(), path, region)
	if err != nil {
		return nil, err
	}

	for i := range policies {
		var obj map[string]any
		if err = json.Unmarshal(policies[i], &obj); err != nil {
			return nil, err
		}

		expandRefs(obj, "", hostOf(r)+gcprest.BasePrefix)

		if policies[i], err = json.Marshal(obj); err != nil {
			return nil, err
		}
	}

	return policies, nil
}

type exchangedPeeringRoute struct {
	DestRange     string `json:"destRange"`
	Type          string `json:"type"`
	NextHopRegion string `json:"nextHopRegion,omitempty"`
	Priority      int    `json:"priority"`
	Imported      bool   `json:"imported"`
	// peering names the peering the route is exchanged over. The API does not
	// return it, but it tells equal ranges of different peers apart.
	peering string
}

// pageKey orders routes by destRange. Subnet ranges are unique within a
// network, so the range and the peering name identify a route.
func (e *exchangedPeeringRoute) pageKey() string { return e.DestRange + " " + e.peering }

type exchangedPeeringRoutesList struct {
	Kind          string                  `json:"kind"`
	ID            string                  `json:"id"`
	Items         []exchangedPeeringRoute `json:"items"`
	NextPageToken string                  `json:"nextPageToken,omitempty"`
	SelfLink      string                  `json:"selfLink"`
}

// listPeeringRoutes serves networks.listPeeringRoutes: the subnet routes this
// network learns from (INCOMING, the default) or announces to (OUTGOING) the
// peer of each active peering, optionally limited to peeringName.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) listPeeringRoutes(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	direction := r.URL.Query().Get("direction")
	if direction == "" {
		direction = directionIncoming
	}

	if direction != directionIncoming && direction != directionOutgoing {
		writeInvalidField(w, "direction", direction, "Must be INCOMING or OUTGOING.")
		return
	}

	v, err := findNetByName(r.Context(), h.net, rp.ResourceName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	host := hostOf(r)
	items := h.exchangedRoutes(r.Context(), v, rp.Project, host, direction, r.URL.Query().Get("peeringName"))

	page, next, ok := gcplist.FilterPage(w, r, items, func(e exchangedPeeringRoute) string { return e.pageKey() })
	if !ok {
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, exchangedPeeringRoutesList{
		Kind:          "compute#exchangedPeeringRoutesList",
		ID:            "projects/" + rp.Project + "/global/networks/" + rp.ResourceName + "/listPeeringRoutes",
		Items:         page,
		NextPageToken: next,
		SelfLink:      gcprest.SelfLink(host, rp.Project, gcprest.ScopeGlobal, "", resourceNetworks, rp.ResourceName) + "/listPeeringRoutes",
	})
}

// exchangedRoutes collects the routes exchanged over the active peerings of a
// network, limited to one peering when peeringName is set.
func (h *Handler) exchangedRoutes(ctx context.Context, v *netdriver.VPCInfo, project, host, direction, peeringName string,
) []exchangedPeeringRoute {
	items := []exchangedPeeringRoute{}

	peerings := h.peeringsView(ctx, v, project, host)

	for i := range peerings {
		p := &peerings[i]
		if p.State != peeringStateActive || (peeringName != "" && p.Name != peeringName) {
			continue
		}

		if direction == directionOutgoing {
			items = append(items, h.subnetPeeringRoutes(ctx, v.ID, p.Name, false)...)
			continue
		}

		peerCtx := projectctx.WithProject(ctx, refProject(p.Network, project))
		if peer, err := findNetByName(peerCtx, h.net, lastSegment(p.Network)); err == nil {
			items = append(items, h.subnetPeeringRoutes(peerCtx, peer.ID, p.Name, true)...)
		}
	}

	return items
}

// subnetPeeringRoutes lists the ranges of a network's subnetworks as exchanged
// subnet routes of the named peering.
func (h *Handler) subnetPeeringRoutes(ctx context.Context, vpcID, peering string, imported bool) []exchangedPeeringRoute {
	subnets, err := h.net.DescribeSubnets(ctx, nil)
	if err != nil {
		return nil
	}

	var out []exchangedPeeringRoute

	for i := range subnets {
		if subnets[i].VPCID != vpcID {
			continue
		}

		ranges := []string{subnets[i].CIDRBlock}

		var secondary []secondaryRange

		if raw := subnets[i].Tags[subnetSecondaryTag]; raw != "" && json.Unmarshal([]byte(raw), &secondary) == nil {
			for _, sr := range secondary {
				ranges = append(ranges, sr.IPCIDRRange)
			}
		}

		for _, cidr := range ranges {
			out = append(out, exchangedPeeringRoute{
				DestRange: cidr, Type: peeringRouteSubnet, NextHopRegion: subnets[i].AvailabilityZone, Imported: imported, peering: peering,
			})
		}
	}

	return out
}

// switchToCustomMode serves networks.switchToCustomMode: an auto mode network
// becomes custom mode. Its subnetworks stay, as ordinary subnetworks, so
// deleting the network no longer removes them.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) switchToCustomMode(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	v, err := findNetByName(r.Context(), h.net, rp.ResourceName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if v.Tags[autoSubnetTag] != trueValue {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid",
			"Invalid value for field 'network': '"+rp.ResourceName+"'. The network is not an auto mode network.")

		return
	}

	subnets, err := h.net.DescribeSubnets(r.Context(), nil)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	for i := range subnets {
		if subnets[i].VPCID == v.ID && subnets[i].Tags[autoCreatedSubnetTag] == trueValue {
			if err := h.net.RemoveSubnetTags(r.Context(), subnets[i].ID, []string{autoCreatedSubnetTag}); err != nil {
				gcprest.WriteCErr(w, err)
				return
			}
		}
	}

	if err := h.net.RemoveVPCTags(r.Context(), v.ID, []string{autoSubnetTag}); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, h.ops.RecordDone(hostOf(r), rp.Project,
		gcprest.ScopeGlobal, "", resourceNetworks, rp.ResourceName, switchToCustomModeAction))
}

// networkUser returns the project-relative path of the first resource that
// still depends on the network and is not a subnetwork or firewall (those are
// guarded by the provider): one of the peerings in the network's tags, a stored
// route, a router, a VPN gateway, packet mirroring, firewall policy association
// or VPC_PEERING address. It returns "" when none does. A peering that only the
// peer network still has does not count: it goes INACTIVE.
func (h *Handler) networkUser(ctx context.Context, project, netName string, tags map[string]string) string {
	if peerings := decodePeerings(tags); len(peerings) > 0 {
		return "projects/" + project + "/global/networks/" + netName + "/peerings/" + peerings[0].Name
	}

	for _, raw := range h.routes.list(project, gcprest.ScopeGlobal) {
		var b routeBody
		if json.Unmarshal(raw, &b) == nil && lastSegment(b.Network) == netName {
			return "projects/" + project + "/global/routes/" + rawName(raw)
		}
	}

	if user := h.routerUser(project, netName); user != "" {
		return user
	}

	if h.netRes != nil {
		path := "projects/" + project + "/global/networks/" + netName
		if user := h.netRes.GCPNetworkUser(ctx, path); user != "" {
			return user
		}
	}

	return h.peeringAddressUser(ctx, project, netName)
}

// routerUser returns the path of the first router of the project on the network.
func (h *Handler) routerUser(project, netName string) string {
	for _, rt := range h.routers.list(project, "") {
		var b struct {
			Name    string `json:"name"`
			Network string `json:"network"`
			Region  string `json:"region"`
		}

		if json.Unmarshal(rt, &b) == nil && lastSegment(b.Network) == netName {
			return "projects/" + project + "/regions/" + lastSegment(b.Region) + "/routers/" + b.Name
		}
	}

	return ""
}

// peeringAddressUser returns the path of the first VPC_PEERING global address
// reserved on the network.
func (h *Handler) peeringAddressUser(ctx context.Context, project, netName string) string {
	for _, raw := range h.addresses.list(ctx, project, gcprest.ScopeGlobal) {
		var a struct {
			Name    string `json:"name"`
			Purpose string `json:"purpose"`
			Network string `json:"network"`
		}

		if json.Unmarshal(raw, &a) == nil && a.Purpose == purposeVPCPeering && lastSegment(a.Network) == netName {
			return "projects/" + project + "/global/addresses/" + a.Name
		}
	}

	return ""
}
