package vnet

import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// Compile-time check that Mock serves effective routes.
var _ driver.AzureEffectiveRoutes = (*Mock)(nil)

// Effective route sources, states and next hop types.
const (
	routeSourceDefault  = "Default"
	routeSourceUser     = "User"
	routeStateActive    = "Active"
	routeStateInvalid   = "Invalid"
	nextHopVnetLocal    = "VnetLocal"
	nextHopVNetPeering  = "VNetPeering"
	nextHopInternet     = "Internet"
	nextHopNone         = "None"
	defaultInternetCIDR = "0.0.0.0/0"
)

// defaultNoneRoutes are the system routes Azure adds with next hop None
// (virtual-networks-udr-overview, "System routes / Default").
func defaultNoneRoutes() []string {
	return []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10"}
}

// ListAzureEffectiveRoutes returns the routes that apply to a network
// interface. Azure answers only while the interface is on a running virtual
// machine ("Output is only returned if the VM is in the running state",
// learn.microsoft.com/azure/virtual-network/diagnose-network-routing-problem).
func (m *Mock) ListAzureEffectiveRoutes(ctx context.Context, resourceGroup, name string) ([]driver.AzureEffectiveRoute, error) {
	nic, err := m.GetNetworkInterface(ctx, resourceGroup, name)
	if err != nil {
		return nil, err
	}

	if nic.VirtualMachineID == "" || m.stoppedVM(ctx, nic.VirtualMachineID) {
		return nil, cerrors.NewReasonf(cerrors.FailedPrecondition, driver.AzureCodeEffectiveRoutesUnavailable,
			"Effective routes of network interface %s are only available while it is attached to a running virtual machine.", name)
	}

	sub, vnet, ok := m.subnetByID(primarySubnetID(nic))
	if !ok {
		return []driver.AzureEffectiveRoute{}, nil
	}

	user, disableBGP := m.userRoutes(ctx, sub)
	routes := m.systemRoutes(ctx, vnet)

	overridden := map[string]bool{}
	for i := range user {
		overridden[user[i].AddressPrefix] = true
	}

	for i := range routes {
		if overridden[routes[i].AddressPrefix] {
			routes[i].State = routeStateInvalid
		}
	}

	routes = append(routes, user...)
	for i := range routes {
		routes[i].DisableBgpRoutePropagation = disableBGP
	}

	return routes, nil
}

// primarySubnetID is the subnet of nic's primary ipConfiguration, or of the
// first one with a subnet when none is primary.
func primarySubnetID(nic *driver.AzureNIC) string {
	var id string

	for i := range nic.IPConfigs {
		if c := &nic.IPConfigs[i]; c.SubnetID != "" && (c.Primary || id == "") {
			id = c.SubnetID
		}
	}

	return id
}

// systemRoutes are the Default routes of vnet: one VnetLocal route per address
// prefix, one VNetPeering route per prefix of each connected peer, the
// Internet default and the None ranges.
func (m *Mock) systemRoutes(ctx context.Context, vnet *vpcData) []driver.AzureEffectiveRoute {
	var out []driver.AzureEffectiveRoute

	add := func(prefix, nextHop string) {
		out = append(out, driver.AzureEffectiveRoute{
			Source: routeSourceDefault, State: routeStateActive, AddressPrefix: prefix, NextHopType: nextHop,
		})
	}

	prefixes := []string{vnet.CIDRBlock}
	if md, ok := m.GetAzureVNetMetadata(ctx, vnet.ID); ok && len(md.AddressPrefixes) > 0 {
		prefixes = md.AddressPrefixes
	}

	for _, p := range prefixes {
		add(p, nextHopVnetLocal)
	}

	for _, peer := range m.ListAzureVNetPeerings(ctx, vnet.ID) {
		if peer.PeeringState != driver.AzurePeeringStateConnected {
			continue
		}

		for _, p := range peer.RemoteAddressSpace {
			add(p, nextHopVNetPeering)
		}
	}

	add(defaultInternetCIDR, nextHopInternet)

	for _, p := range defaultNoneRoutes() {
		add(p, nextHopNone)
	}

	return out
}

// userRoutes returns the routes of the route table on sub and that table's
// disableBgpRoutePropagation, or nothing when the subnet has no route table.
func (m *Mock) userRoutes(ctx context.Context, sub *subnetData) (routes []driver.AzureEffectiveRoute, disableBGP bool) {
	ref, ok := driver.ParseAzureResourceID(sub.Tags[armSubnetRouteTableTag])
	if !ok || !strings.EqualFold(ref.Type, "routeTables") {
		return nil, false
	}

	for _, rt := range m.routeTables.SortedValues() {
		if rt.Tags[armRouteTableNameTag] != ref.Name || !strings.EqualFold(rt.Tags[armRouteTableRGTag], ref.ResourceGroup) {
			continue
		}

		md, found := m.GetAzureRouteTableMetadata(ctx, rt.ID)
		if !found {
			return nil, false
		}

		for _, r := range md.Routes {
			routes = append(routes, driver.AzureEffectiveRoute{
				Name: r.Name, Source: routeSourceUser, State: routeStateActive,
				AddressPrefix: r.AddressPrefix, NextHopType: r.NextHopType, NextHopIPAddress: r.NextHopIPAddress,
			})
		}

		return routes, md.DisableBgpRoutePropagation != nil && *md.DisableBgpRoutePropagation
	}

	return nil, false
}
