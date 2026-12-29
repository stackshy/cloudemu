package vpc

import (
	"context"
	"encoding/json"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcplist"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

const (
	getRouterStatusAction   = "getRouterStatus"
	getNatMappingInfoAction = "getNatMappingInfo"
	natAllocateAutoOnly     = "AUTO_ONLY"
)

type natStatus struct {
	Name                          string   `json:"name"`
	UserAllocatedNatIPResources   []string `json:"userAllocatedNatIpResources"`
	UserAllocatedNatIPs           []string `json:"userAllocatedNatIps"`
	AutoAllocatedNatIPs           []string `json:"autoAllocatedNatIps"`
	DrainUserAllocatedNatIPs      []string `json:"drainUserAllocatedNatIps"`
	DrainAutoAllocatedNatIPs      []string `json:"drainAutoAllocatedNatIps"`
	MinExtraNatIPsNeeded          int      `json:"minExtraNatIpsNeeded"`
	NumVMEndpointsWithNatMappings int      `json:"numVmEndpointsWithNatMappings"`
}

type routerStatus struct {
	Network             string            `json:"network"`
	BestRoutes          []json.RawMessage `json:"bestRoutes"`
	BestRoutesForRouter []json.RawMessage `json:"bestRoutesForRouter"`
	BGPPeerStatus       []json.RawMessage `json:"bgpPeerStatus"`
	NatStatus           []natStatus       `json:"natStatus"`
}

type routerStatusResponse struct {
	Kind   string       `json:"kind"`
	Result routerStatus `json:"result"`
}

type vmEndpointNatMappingsList struct {
	Kind          string            `json:"kind"`
	ID            string            `json:"id"`
	Result        []json.RawMessage `json:"result"`
	NextPageToken string            `json:"nextPageToken,omitempty"`
	SelfLink      string            `json:"selfLink"`
}

// routerReadAction serves the GET actions of a router.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) routerReadAction(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if r.Method != http.MethodGet || (rp.Action != getRouterStatusAction && rp.Action != getNatMappingInfoAction) {
		if r.Method == http.MethodGet {
			gcprest.WriteCErr(w, cerrors.New(cerrors.NotFound, "unknown router action "+rp.Action))
		} else {
			gcprest.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, gcprest.ReasonMethodNotAllowed, "method not allowed"))
		}

		return
	}

	body, err := h.routers.get(r.Context(), rp.Project, rp.ScopeName, rp.ResourceName)
	if err != nil {
		writeLookupError(w, err, kindRouter, rp.ResourceName)
		return
	}

	if rp.Action == getNatMappingInfoAction {
		h.writeNatMappingInfo(w, r, rp)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, routerStatusResponse{
		Kind: "compute#routerStatusResponse", Result: h.routerStatusOf(r.Context(), rp, body),
	})
}

// routerStatusOf derives the status of a router from its stored body.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) routerStatusOf(ctx context.Context, rp gcprest.ResourcePath, body json.RawMessage) routerStatus {
	var rt struct {
		Network string `json:"network"`
		Nats    []struct {
			Name        string   `json:"name"`
			NatIPs      []string `json:"natIps"`
			AllocateOpt string   `json:"natIpAllocateOption"`
		} `json:"nats"`
	}

	_ = json.Unmarshal(body, &rt)

	status := routerStatus{
		Network:             rt.Network,
		BestRoutes:          []json.RawMessage{},
		BestRoutesForRouter: []json.RawMessage{},
		BGPPeerStatus:       []json.RawMessage{},
		NatStatus:           []natStatus{},
	}

	for _, n := range rt.Nats {
		ns := natStatus{
			Name: n.Name, UserAllocatedNatIPResources: []string{}, UserAllocatedNatIPs: []string{},
			AutoAllocatedNatIPs: []string{}, DrainUserAllocatedNatIPs: []string{}, DrainAutoAllocatedNatIPs: []string{},
		}

		for _, link := range n.NatIPs {
			ns.UserAllocatedNatIPResources = append(ns.UserAllocatedNatIPResources, link)

			if ab, err := h.addresses.get(ctx, rp.Project, rp.ScopeName, lastSegment(link)); err == nil {
				ns.UserAllocatedNatIPs = append(ns.UserAllocatedNatIPs, addressIP(ab))
			}
		}

		if n.AllocateOpt == natAllocateAutoOnly {
			ns.AutoAllocatedNatIPs = append(ns.AutoAllocatedNatIPs, h.gce.ExternalIPGCP(ctx, rp.ScopeName, "nat/"+n.Name))
		}

		status.NatStatus = append(status.NatStatus, ns)
	}

	return status
}

// writeNatMappingInfo answers getNatMappingInfo with the per-VM NAT mappings.
// No data plane runs, so no VM holds a mapping and the list is empty.
//
//nolint:gocritic // rp is a request-scoped value
func (*Handler) writeNatMappingInfo(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	page, next, ok := gcplist.FilterPage(w, r, []json.RawMessage{}, rawName)
	if !ok {
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, vmEndpointNatMappingsList{
		Kind:          "compute#vmEndpointNatMappingsList",
		ID:            "projects/" + rp.Project + "/regions/" + rp.ScopeName + "/routers/" + rp.ResourceName + "/getNatMappingInfo",
		Result:        page,
		NextPageToken: next,
		SelfLink: gcprest.SelfLink(hostOf(r), rp.Project, gcprest.ScopeRegions, rp.ScopeName, resourceRouters, rp.ResourceName) +
			"/getNatMappingInfo",
	})
}

type routersScopedList struct {
	Routers []json.RawMessage `json:"routers,omitempty"`
	Warning *scopedWarning    `json:"warning,omitempty"`
}

type routerAggregatedListResponse struct {
	Kind          string                       `json:"kind"`
	ID            string                       `json:"id"`
	Items         map[string]routersScopedList `json:"items"`
	SelfLink      string                       `json:"selfLink"`
	NextPageToken string                       `json:"nextPageToken,omitempty"`
}

// aggregatedListRouters serves aggregated/routers: every router of the
// project grouped by region, with the empty global bucket real compute adds.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) aggregatedListRouters(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	bodies, err := h.routers.list(r.Context(), rp.Project, "")
	if err != nil {
		writeNetError(w, err)
		return
	}

	all := make([]gcplist.Scoped[json.RawMessage], 0, len(bodies))

	for _, body := range bodies {
		var b struct {
			Region string `json:"region"`
		}

		_ = json.Unmarshal(body, &b)
		all = append(all, gcplist.Scoped[json.RawMessage]{Scope: "regions/" + lastSegment(b.Region), Item: body})
	}

	grouped, next, ok := gcplist.AggregatedPage(w, r, all, rawName)
	if !ok {
		return
	}

	items := make(map[string]routersScopedList, len(grouped))
	for key, list := range grouped {
		items[key] = routersScopedList{Routers: list}
	}

	if _, ok := items[gcprest.ScopeGlobal]; !ok {
		items[gcprest.ScopeGlobal] = routersScopedList{
			Warning: &scopedWarning{Code: noResultsOnPageStr, Message: noGlobalResultsMsg},
		}
	}

	host := hostOf(r)

	gcprest.WriteJSON(w, http.StatusOK, routerAggregatedListResponse{
		Kind:          "compute#routerAggregatedList",
		ID:            "projects/" + rp.Project + "/aggregated/routers",
		Items:         items,
		SelfLink:      host + "/compute/v1/projects/" + rp.Project + "/aggregated/routers",
		NextPageToken: next,
	})
}
