package vnet

import (
	"context"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// subResEffectiveRoutes is the NIC action InterfacesClient.BeginGetEffectiveRouteTable
// posts to.
const subResEffectiveRoutes = "effectiveRouteTable"

// Effective route sources, states and the next hop types only the system
// routes use.
const (
	routeSourceDefault  = "Default"
	routeSourceUser     = "User"
	routeStateActive    = "Active"
	routeStateInvalid   = "Invalid"
	nextHopVNetPeering  = "VNetPeering"
	defaultInternetCIDR = "0.0.0.0/0"
)

// defaultNoneRoutes are the system routes Azure adds with next hop None
// (virtual-networks-udr-overview, "System routes / Default").
func defaultNoneRoutes() []string {
	return []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10"}
}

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

// getEffectiveRouteTable serves POST .../networkInterfaces/{nic}/effectiveRouteTable:
// the system routes of the NIC's VNet (its address space, connected peerings,
// the Internet default and the reserved None ranges) followed by the user
// routes of the route table on the NIC's subnet. A user route whose prefix
// matches a system route makes that system route Invalid, as ARM reports it.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) getEffectiveRouteTable(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath,
	svc netdriver.AzureNetworkInterfaces,
) {
	nic, err := svc.GetNetworkInterface(r.Context(), rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	if !h.onRunningVM(r.Context(), nic.VirtualMachineID) {
		azurearm.WriteError(w, http.StatusBadRequest, "BadRequest", "Effective routes of network interface "+rp.ResourceName+
			" are only available while it is attached to a running virtual machine.")

		return
	}

	out := effectiveRouteListResponse{Value: []effectiveRoute{}}

	_, sub, vnet := h.nicPrimarySubnet(r.Context(), nic)
	if sub == nil {
		azurearm.WriteJSON(w, http.StatusOK, out)
		return
	}

	user, disableBGP := h.subnetUserRoutes(r.Context(), sub)
	system := h.systemRoutes(r.Context(), vnet)

	overridden := map[string]bool{}
	for i := range user {
		overridden[user[i].AddressPrefix[0]] = true
	}

	for i := range system {
		system[i].DisableBgpRoutePropagation = disableBGP
		if overridden[system[i].AddressPrefix[0]] {
			system[i].State = routeStateInvalid
		}
	}

	for i := range user {
		user[i].DisableBgpRoutePropagation = disableBGP
	}

	out.Value = append(append(out.Value, system...), user...)

	azurearm.WriteJSON(w, http.StatusOK, out)
}

// systemRoutes are the Default routes of vnet: one VnetLocal route per
// address prefix, one VNetPeering route per prefix of each connected peer,
// the Internet default and the None ranges.
func (h *Handler) systemRoutes(ctx context.Context, vnet *netdriver.VPCInfo) []effectiveRoute {
	var out []effectiveRoute

	_, prefixes := h.vnetLocationPrefixes(ctx, vnet)
	for _, p := range prefixes {
		out = append(out, systemRoute(p, nextHopVnetLocal))
	}

	if meta, ok := h.azureMeta(); ok {
		for _, peer := range meta.ListAzureVNetPeerings(ctx, vnet.ID) {
			if peer.PeeringState != netdriver.AzurePeeringStateConnected {
				continue
			}

			for _, p := range peer.RemoteAddressSpace {
				out = append(out, systemRoute(p, nextHopVNetPeering))
			}
		}
	}

	out = append(out, systemRoute(defaultInternetCIDR, nextHopInternet))

	for _, p := range defaultNoneRoutes() {
		out = append(out, systemRoute(p, nextHopNone))
	}

	return out
}

func systemRoute(prefix, nextHop string) effectiveRoute {
	return effectiveRoute{
		Source:           routeSourceDefault,
		State:            routeStateActive,
		AddressPrefix:    []string{prefix},
		NextHopIPAddress: []string{},
		NextHopType:      nextHop,
	}
}

// subnetUserRoutes returns the routes of the route table associated with sub
// and that table's disableBgpRoutePropagation, or nothing when the subnet has
// no route table.
func (h *Handler) subnetUserRoutes(ctx context.Context, sub *netdriver.SubnetInfo) ([]effectiveRoute, bool) {
	rtARMID := tagOr(sub.Tags, armSubnetRouteTableTag, "")
	if rtARMID == "" {
		return nil, false
	}

	rtRP, ok := azurearm.ParsePath(rtARMID)
	if !ok || !strings.EqualFold(rtRP.ResourceType, typeRouteTable) {
		return nil, false
	}

	info, err := h.findRouteTableInGroup(ctx, rtRP.ResourceGroup, rtRP.ResourceName)
	if err != nil {
		return nil, false
	}

	meta, ok := h.azureMeta()
	if !ok {
		return nil, false
	}

	md, found := meta.GetAzureRouteTableMetadata(ctx, info.ID)
	if !found {
		return nil, false
	}

	out := make([]effectiveRoute, 0, len(md.Routes))

	for _, rt := range md.Routes {
		hops := []string{}
		if rt.NextHopIPAddress != "" {
			hops = []string{rt.NextHopIPAddress}
		}

		out = append(out, effectiveRoute{
			Name:             rt.Name,
			Source:           routeSourceUser,
			State:            routeStateActive,
			AddressPrefix:    []string{rt.AddressPrefix},
			NextHopIPAddress: hops,
			NextHopType:      rt.NextHopType,
		})
	}

	disableBGP := md.DisableBgpRoutePropagation != nil && *md.DisableBgpRoutePropagation

	return out, disableBGP
}

// onRunningVM reports whether vmID names a running VM. Azure returns effective
// routes only in that case ("Output is only returned if the VM is in the
// running state", learn.microsoft.com/azure/virtual-network/diagnose-network-routing-problem).
// Without a VM resolver, being attached is enough.
func (h *Handler) onRunningVM(ctx context.Context, vmID string) bool {
	if vmID == "" {
		return false
	}

	if h.vmPower == nil {
		return true
	}

	state, ok := h.vmPower(ctx, vmID)

	return ok && state == "running"
}
