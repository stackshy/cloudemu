package vnet

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// subResEffectiveRoutes is the NIC action InterfacesClient.BeginGetEffectiveRouteTable
// posts to.
const subResEffectiveRoutes = "effectiveRouteTable"

type effectiveRoute struct {
	Name                       string   `json:"name,omitempty"`
	Source                     string   `json:"source"`
	State                      string   `json:"state"`
	AddressPrefix              []string `json:"addressPrefix"`
	NextHopIPAddress           []string `json:"nextHopIpAddress"`
	NextHopType                string   `json:"nextHopType"`
	DisableBgpRoutePropagation bool     `json:"disableBgpRoutePropagation"`
}

type effectiveRouteListResponse struct {
	Value []effectiveRoute `json:"value"`
}

// getEffectiveRouteTable serves POST .../networkInterfaces/{nic}/effectiveRouteTable.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) getEffectiveRouteTable(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	svc, ok := h.net.(netdriver.AzureEffectiveRoutes)
	if !ok {
		azurearm.WriteChildNotImplemented(w, &rp)
		return
	}

	routes, err := svc.ListAzureEffectiveRoutes(r.Context(), rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := effectiveRouteListResponse{Value: make([]effectiveRoute, 0, len(routes))}

	for i := range routes {
		rt := &routes[i]

		hops := []string{}
		if rt.NextHopIPAddress != "" {
			hops = append(hops, rt.NextHopIPAddress)
		}

		out.Value = append(out.Value, effectiveRoute{
			Name:                       rt.Name,
			Source:                     rt.Source,
			State:                      rt.State,
			AddressPrefix:              []string{rt.AddressPrefix},
			NextHopIPAddress:           hops,
			NextHopType:                rt.NextHopType,
			DisableBgpRoutePropagation: rt.DisableBgpRoutePropagation,
		})
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}
