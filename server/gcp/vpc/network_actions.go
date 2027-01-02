package vpc

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"

	"github.com/stackshy/cloudemu/v2/server/wire/gcplist"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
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
	if _, err := h.gce.FindNetworkGCP(r.Context(), rp.ResourceName); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	rules, err := h.firewalls.ListGCPFirewalls(r.Context())
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	out := make([]firewallResponse, 0, len(rules))

	for i := range rules {
		if rules[i].Network == rp.ResourceName {
			out = append(out, toFirewallResponse(&rules[i], rp.Project, hostOf(r)))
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
		writeNetError(w, err)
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

	v, err := h.gce.FindNetworkGCP(r.Context(), rp.ResourceName)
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

		peerCtx := scope.WithProject(ctx, refProject(p.Network, project))
		if peer, err := h.gce.FindNetworkGCP(peerCtx, lastSegment(p.Network)); err == nil {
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
