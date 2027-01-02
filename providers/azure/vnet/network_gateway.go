package vnet

import (
	"cmp"
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Compile-time check that Mock serves the Azure network-gateway surface.
var _ driver.AzureNetworkGateways = (*Mock)(nil)

// gatewayKey composes the store key from the ARM addressing pair. Resource-group
// names are case-insensitive in Azure, so it is lower-cased; the resource name is
// preserved as-is, mirroring asgKey.
func gatewayKey(sub, resourceGroup, name string) string {
	return scope.ARMKey(sub, groupKey(resourceGroup, name))
}

// Virtual network gateways.

// PutAzureVirtualNetworkGateway creates or replaces a virtual network gateway in
// place, keyed by (resourceGroup, name), so a repeat createOrUpdate PUT updates
// rather than duplicating.
//
//cloudemu:operation arm
//nolint:gocritic // hugeParam: gw mirrors the AzureNetworkGateways driver signature.
func (m *Mock) PutAzureVirtualNetworkGateway(
	ctx context.Context, gw driver.AzureVirtualNetworkGateway,
) driver.AzureVirtualNetworkGateway {
	stored := cloneVNG(gw)
	stored.Subscription = cmp.Or(gw.Subscription, m.subOf(ctx, m.azureVNGateways, groupKey(gw.ResourceGroup, gw.Name)))
	m.azureVNGateways.Set(gatewayKey(stored.Subscription, gw.ResourceGroup, gw.Name), stored)

	return cloneVNG(stored)
}

// GetAzureVirtualNetworkGateway returns the gateway identified by (resourceGroup, name).
func (m *Mock) GetAzureVirtualNetworkGateway(
	ctx context.Context, resourceGroup, name string,
) (driver.AzureVirtualNetworkGateway, bool) {
	gw, ok := m.azureVNGateways.Get(gatewayKey(m.subOf(ctx, m.azureVNGateways, groupKey(resourceGroup, name)), resourceGroup, name))
	if !ok {
		return driver.AzureVirtualNetworkGateway{}, false
	}

	return cloneVNG(gw), true
}

// FindAzureVirtualNetworkGateway returns the gateway identified by (resourceGroup, name) or NotFound.
//
//cloudemu:name GetAzureVirtualNetworkGateway
func (m *Mock) FindAzureVirtualNetworkGateway(
	ctx context.Context, resourceGroup, name string,
) (driver.AzureVirtualNetworkGateway, error) {
	v, ok := m.GetAzureVirtualNetworkGateway(ctx, resourceGroup, name)

	return v, foundNamed(ok, "virtual network gateway", name)
}

// DeleteAzureVirtualNetworkGateway removes the gateway, reporting whether it existed.
//
//cloudemu:operation arm
func (m *Mock) DeleteAzureVirtualNetworkGateway(ctx context.Context, resourceGroup, name string) bool {
	sub := m.subOf(ctx, m.azureVNGateways, groupKey(resourceGroup, name))
	defer m.Extensions().Deleted(ctx, nil, sub, resourceGroup, "Microsoft.Network/virtualNetworkGateways", name)

	return m.azureVNGateways.Delete(gatewayKey(sub, resourceGroup, name))
}

// ListAzureVirtualNetworkGateways returns the gateways in a resource group, or all
// when resourceGroup is empty (subscription-wide list), ordered by key.
func (m *Mock) ListAzureVirtualNetworkGateways(
	ctx context.Context, resourceGroup string,
) []driver.AzureVirtualNetworkGateway {
	out := make([]driver.AzureVirtualNetworkGateway, 0)

	values := m.azureVNGateways.SortedValues()
	for i := range values {
		if resourceGroup != "" && !strings.EqualFold(values[i].ResourceGroup, resourceGroup) || !scope.Lists(ctx, values[i].Subscription) {
			continue
		}

		out = append(out, cloneVNG(values[i]))
	}

	return out
}

// Local network gateways.

// PutAzureLocalNetworkGateway creates or replaces a local network gateway in place.
//
//cloudemu:operation arm
//nolint:gocritic // hugeParam: gw mirrors the AzureNetworkGateways driver signature.
func (m *Mock) PutAzureLocalNetworkGateway(
	ctx context.Context, gw driver.AzureLocalNetworkGateway,
) driver.AzureLocalNetworkGateway {
	stored := cloneLNG(gw)
	stored.Subscription = cmp.Or(gw.Subscription, m.subOf(ctx, m.azureLNGateways, groupKey(gw.ResourceGroup, gw.Name)))
	m.azureLNGateways.Set(gatewayKey(stored.Subscription, gw.ResourceGroup, gw.Name), stored)

	return cloneLNG(stored)
}

// GetAzureLocalNetworkGateway returns the local gateway identified by (resourceGroup, name).
func (m *Mock) GetAzureLocalNetworkGateway(
	ctx context.Context, resourceGroup, name string,
) (driver.AzureLocalNetworkGateway, bool) {
	gw, ok := m.azureLNGateways.Get(gatewayKey(m.subOf(ctx, m.azureLNGateways, groupKey(resourceGroup, name)), resourceGroup, name))
	if !ok {
		return driver.AzureLocalNetworkGateway{}, false
	}

	return cloneLNG(gw), true
}

// FindAzureLocalNetworkGateway returns the local gateway identified by (resourceGroup, name) or NotFound.
//
//cloudemu:name GetAzureLocalNetworkGateway
func (m *Mock) FindAzureLocalNetworkGateway(
	ctx context.Context, resourceGroup, name string,
) (driver.AzureLocalNetworkGateway, error) {
	v, ok := m.GetAzureLocalNetworkGateway(ctx, resourceGroup, name)

	return v, foundNamed(ok, "local network gateway", name)
}

// DeleteAzureLocalNetworkGateway removes the local gateway, reporting whether it existed.
//
//cloudemu:operation arm
func (m *Mock) DeleteAzureLocalNetworkGateway(ctx context.Context, resourceGroup, name string) bool {
	sub := m.subOf(ctx, m.azureLNGateways, groupKey(resourceGroup, name))
	defer m.Extensions().Deleted(ctx, nil, sub, resourceGroup, "Microsoft.Network/localNetworkGateways", name)

	return m.azureLNGateways.Delete(gatewayKey(sub, resourceGroup, name))
}

// ListAzureLocalNetworkGateways returns the local gateways in a resource group, or
// all when resourceGroup is empty (subscription-wide list), ordered by key.
func (m *Mock) ListAzureLocalNetworkGateways(
	ctx context.Context, resourceGroup string,
) []driver.AzureLocalNetworkGateway {
	out := make([]driver.AzureLocalNetworkGateway, 0)

	values := m.azureLNGateways.SortedValues()
	for i := range values {
		if resourceGroup != "" && !strings.EqualFold(values[i].ResourceGroup, resourceGroup) || !scope.Lists(ctx, values[i].Subscription) {
			continue
		}

		out = append(out, cloneLNG(values[i]))
	}

	return out
}

// Gateway connections.

// PutAzureVirtualNetworkGatewayConnection creates or replaces a connection in place.
//
//cloudemu:operation arm
//nolint:gocritic // hugeParam: conn mirrors the AzureNetworkGateways driver signature.
func (m *Mock) PutAzureVirtualNetworkGatewayConnection(
	ctx context.Context, conn driver.AzureVirtualNetworkGatewayConnection,
) driver.AzureVirtualNetworkGatewayConnection {
	stored := cloneConn(conn)
	stored.Subscription = cmp.Or(conn.Subscription, m.subOf(ctx, m.azureGWConnections, groupKey(conn.ResourceGroup, conn.Name)))
	m.azureGWConnections.Set(gatewayKey(stored.Subscription, conn.ResourceGroup, conn.Name), stored)

	return cloneConn(stored)
}

// GetAzureVirtualNetworkGatewayConnection returns the connection identified by (resourceGroup, name).
func (m *Mock) GetAzureVirtualNetworkGatewayConnection(
	ctx context.Context, resourceGroup, name string,
) (driver.AzureVirtualNetworkGatewayConnection, bool) {
	conn, ok := m.azureGWConnections.Get(gatewayKey(m.subOf(ctx, m.azureGWConnections, groupKey(resourceGroup, name)), resourceGroup, name))
	if !ok {
		return driver.AzureVirtualNetworkGatewayConnection{}, false
	}

	return cloneConn(conn), true
}

// FindAzureVirtualNetworkGatewayConnection returns the connection identified by (resourceGroup, name) or NotFound.
//
//cloudemu:name GetAzureVirtualNetworkGatewayConnection
func (m *Mock) FindAzureVirtualNetworkGatewayConnection(
	ctx context.Context, resourceGroup, name string,
) (driver.AzureVirtualNetworkGatewayConnection, error) {
	v, ok := m.GetAzureVirtualNetworkGatewayConnection(ctx, resourceGroup, name)

	return v, foundNamed(ok, "connection", name)
}

// DeleteAzureVirtualNetworkGatewayConnection removes the connection, reporting whether it existed.
//
//cloudemu:operation arm
func (m *Mock) DeleteAzureVirtualNetworkGatewayConnection(ctx context.Context, resourceGroup, name string) bool {
	sub := m.subOf(ctx, m.azureGWConnections, groupKey(resourceGroup, name))
	defer m.Extensions().Deleted(ctx, nil, sub, resourceGroup, "Microsoft.Network/connections", name)

	return m.azureGWConnections.Delete(gatewayKey(sub, resourceGroup, name))
}

// ListAzureVirtualNetworkGatewayConnections returns the connections in a resource
// group, or all when resourceGroup is empty (subscription-wide list), ordered by key.
func (m *Mock) ListAzureVirtualNetworkGatewayConnections(
	ctx context.Context, resourceGroup string,
) []driver.AzureVirtualNetworkGatewayConnection {
	out := make([]driver.AzureVirtualNetworkGatewayConnection, 0)

	values := m.azureGWConnections.SortedValues()
	for i := range values {
		if resourceGroup != "" && !strings.EqualFold(values[i].ResourceGroup, resourceGroup) || !scope.Lists(ctx, values[i].Subscription) {
			continue
		}

		out = append(out, cloneConn(values[i]))
	}

	return out
}

// Clone helpers deep-copy the tag map and any slices so stored and returned
// values never alias a caller's containers.

//nolint:gocritic // hugeParam: gw mirrors the AzureNetworkGateways driver signature.
func cloneVNG(gw driver.AzureVirtualNetworkGateway) driver.AzureVirtualNetworkGateway {
	out := gw
	out.Location = cmp.Or(out.Location, defaultLocation)
	out.Tags = maybeCopyTags(gw.Tags)

	if len(gw.IPConfigurations) > 0 {
		out.IPConfigurations = append([]driver.AzureGatewayIPConfiguration(nil), gw.IPConfigurations...)
	}

	out.BgpSettings = cloneBgp(gw.BgpSettings)

	return out
}

//nolint:gocritic // hugeParam: gw mirrors the AzureNetworkGateways driver signature.
func cloneLNG(gw driver.AzureLocalNetworkGateway) driver.AzureLocalNetworkGateway {
	out := gw
	out.Location = cmp.Or(out.Location, defaultLocation)
	out.Tags = maybeCopyTags(gw.Tags)

	if len(gw.AddressPrefixes) > 0 {
		out.AddressPrefixes = append([]string(nil), gw.AddressPrefixes...)
	}

	out.BgpSettings = cloneBgp(gw.BgpSettings)

	return out
}

//nolint:gocritic // hugeParam: conn mirrors the AzureNetworkGateways driver signature.
func cloneConn(conn driver.AzureVirtualNetworkGatewayConnection) driver.AzureVirtualNetworkGatewayConnection {
	out := conn
	out.Location = cmp.Or(out.Location, defaultLocation)
	out.Tags = maybeCopyTags(conn.Tags)

	return out
}

func cloneBgp(in *driver.AzureGatewayBgpSettings) *driver.AzureGatewayBgpSettings {
	if in == nil {
		return nil
	}

	cp := *in

	return &cp
}

// maybeCopyTags copies a non-empty tag map and leaves an empty one nil, so a
// clone never aliases the caller's map yet an absent map stays absent.
func maybeCopyTags(tags map[string]string) map[string]string {
	if len(tags) == 0 {
		return nil
	}

	return copyTags(tags)
}
