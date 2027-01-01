package vnet

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// The tags that record the resource group of a resource the portable model has
// no field for.
const (
	tagNSGGroup        = "cloudemu:azureNSGResourceGroup"
	tagRouteTableGroup = "cloudemu:azureRouteTableResourceGroup"
	tagPublicIPGroup   = "cloudemu:azurePublicIPResourceGroup"
	tagNATGatewayGroup = "cloudemu:azureNatGatewayResourceGroup"
)

// The tags that record the ARM name of such a resource.
const (
	tagNSGName        = "cloudemu:azureNSGName"
	tagPublicIPName   = "cloudemu:azurePublicIP"
	tagNATGatewayName = "cloudemu:azureNatGatewayName"
)

// PurgePhase implements scope.PurgePhaser.
func (*Mock) PurgePhase() int { return scope.PurgePhaseNetwork }

// resourceTypes lists the kinds of AzureNetworkResource.
func resourceTypes() []string {
	return []string{
		driver.AzureTypeNetworkWatchers, driver.AzureTypeDdosProtectionPlans, driver.AzureTypeVirtualWans,
		driver.AzureTypeIPGroups, driver.AzureTypeServiceEndpointPolicies,
	}
}

// Holds returns the id of a network resource in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	tagged := func(sub string, tags map[string]string, key, id string) (scope.Scope, string) {
		return scope.Scope{Subscription: sub, ResourceGroup: tags[key]}, id
	}

	id := cmp.Or(
		containers.Held(m.nics, in, providerNamespace, "networkInterfaces", func(v *nicData) (scope.Scope, string) {
			return scope.Scope{Subscription: v.Subscription, ResourceGroup: v.ResourceGroup}, v.Name
		}),
		containers.Held(m.natGateways, in, providerNamespace, "natGateways", func(v *natGatewayData) (scope.Scope, string) {
			return tagged(v.Subscription, v.Tags, tagNATGatewayGroup, v.ID)
		}),
		containers.Held(m.eips, in, providerNamespace, "publicIPAddresses", func(v *eipData) (scope.Scope, string) {
			return tagged(v.Subscription, v.Tags, tagPublicIPGroup, v.AllocationID)
		}),
		containers.Held(m.vpcs, in, providerNamespace, "virtualNetworks", func(v *vpcData) (scope.Scope, string) {
			return tagged(v.Subscription, v.Tags, armVNetRGTag, v.ID)
		}),
		containers.Held(m.securityGroups, in, providerNamespace, "networkSecurityGroups", func(v *sgData) (scope.Scope, string) {
			return tagged(v.Subscription, v.Tags, tagNSGGroup, v.ID)
		}),
		containers.Held(m.routeTables, in, providerNamespace, "routeTables", func(v *routeTableData) (scope.Scope, string) {
			return tagged(v.Subscription, v.Tags, tagRouteTableGroup, v.ID)
		}),
	)

	return cmp.Or(id, m.heldNative(in)), nil
}

// heldNative looks at the resources that only Azure has.
func (m *Mock) heldNative(in scope.Scope) string {
	group := func(sub, rg, name string) (scope.Scope, string) {
		return scope.Scope{Subscription: sub, ResourceGroup: rg}, name
	}

	return cmp.Or(
		containers.HeldValue(m.azureASGs, in, providerNamespace, "applicationSecurityGroups",
			func(v *driver.AzureApplicationSecurityGroup) (scope.Scope, string) {
				return group(v.Subscription, v.ResourceGroup, v.Name)
			}),
		containers.HeldValue(m.azurePrefixes, in, providerNamespace, "publicIPPrefixes",
			func(v *driver.AzurePublicIPPrefix) (scope.Scope, string) {
				return group(v.Subscription, v.ResourceGroup, v.Name)
			}),
		containers.HeldValue(m.azureGWConnections, in, providerNamespace, "connections",
			func(v *driver.AzureVirtualNetworkGatewayConnection) (scope.Scope, string) {
				return group(v.Subscription, v.ResourceGroup, v.Name)
			}),
		containers.HeldValue(m.azureVNGateways, in, providerNamespace, "virtualNetworkGateways",
			func(v *driver.AzureVirtualNetworkGateway) (scope.Scope, string) {
				return group(v.Subscription, v.ResourceGroup, v.Name)
			}),
		containers.HeldValue(m.azureLNGateways, in, providerNamespace, "localNetworkGateways",
			func(v *driver.AzureLocalNetworkGateway) (scope.Scope, string) {
				return group(v.Subscription, v.ResourceGroup, v.Name)
			}),
		containers.HeldValue(m.azurePrivateEndpoints, in, providerNamespace, "privateEndpoints",
			func(v *driver.AzurePrivateEndpoint) (scope.Scope, string) {
				return group(v.Subscription, v.ResourceGroup, v.Name)
			}),
		containers.HeldValue(m.azurePrivateLinkServices, in, providerNamespace, "privateLinkServices",
			func(v *driver.AzurePrivateLinkService) (scope.Scope, string) {
				return group(v.Subscription, v.ResourceGroup, v.Name)
			}),
		containers.HeldValue(m.azureNetResources, in, providerNamespace, "networkResources",
			func(v *driver.AzureNetworkResource) (scope.Scope, string) {
				return group(v.Subscription, v.ResourceGroup, v.Name)
			}),
	)
}

// Purge deletes every network resource in the resource group in: a resource
// before the ones it uses. The compute service went first, so no NIC is
// attached any more; a NAT gateway lets go of its public IP before that is
// released. What uses a resource from another group does not keep it.
func (m *Mock) Purge(ctx context.Context, in scope.Scope) error {
	ctx = scope.Covering(ctx, in)
	rg := in.ResourceGroup
	if rg == "" {
		return nil
	}

	nsgOwner := func(v *sgData) (string, string) { return v.Subscription, v.Tags[tagNSGGroup] }
	rtOwner := func(v *routeTableData) (string, string) { return v.Subscription, v.Tags[tagRouteTableGroup] }

	nics, err := m.ListNetworkInterfaces(ctx, rg)
	err = errors.Join(err,
		containers.DeleteEach(nics, func(v *driver.AzureNIC) error {
			return m.DeleteNetworkInterface(scope.WithSubscription(ctx, v.Subscription), v.ResourceGroup, v.Name)
		}),
		purgeTagged(ctx, m.natGateways, rg, func(v *natGatewayData) (string, string) { return v.Subscription, v.Tags[tagNATGatewayGroup] },
			func(id string) error { return m.deleteNATGateway(ctx, id) }),
		purgeTagged(ctx, m.eips, rg, func(v *eipData) (string, string) { return v.Subscription, v.Tags[tagPublicIPGroup] },
			func(id string) error { return m.releaseAddress(ctx, id) }),
		purgeTagged(ctx, m.vpcs, rg, func(v *vpcData) (string, string) { return v.Subscription, v.Tags[armVNetRGTag] }, func(id string) error {
			m.DeleteAzureVNetMetadata(ctx, id)

			return m.deleteVPC(ctx, id)
		}),
		purgeTagged(ctx, m.securityGroups, rg, nsgOwner, func(id string) error {
			m.DeleteAzureNSGMetadata(ctx, id)

			return m.deleteSecurityGroup(ctx, id)
		}),
		purgeTagged(ctx, m.routeTables, rg, rtOwner, func(id string) error {
			m.DeleteAzureRouteTableMetadata(ctx, id)

			return m.deleteRouteTable(ctx, id)
		}),
	)

	m.purgeNative(ctx, rg)

	return err
}

// purgeTagged deletes the records of s whose group is rg, by their key, which
// is their id.
func purgeTagged[T any](
	ctx context.Context, s *memstore.Store[*T], rg string, group func(*T) (sub, rg string), del func(id string) error,
) error {
	keys := s.Keys()
	slices.Sort(keys)

	return containers.DeleteEach(keys, func(id *string) error {
		v, ok := s.Get(*id)
		if !ok {
			return nil
		}

		if sub, have := group(v); !strings.EqualFold(have, rg) || !scope.Lists(ctx, sub) {
			return nil
		}

		return del(*id)
	})
}

// purgeNative deletes the resources that only Azure has.
func (m *Mock) purgeNative(ctx context.Context, rg string) {
	for _, v := range m.ListAzureApplicationSecurityGroups(ctx, rg) {
		m.DeleteAzureApplicationSecurityGroup(ctx, v.ResourceGroup, v.Name)
	}

	for _, v := range m.ListAzurePublicIPPrefixes(ctx, rg) { //nolint:gocritic // rangeValCopy: a few prefixes
		m.DeleteAzurePublicIPPrefix(ctx, v.ResourceGroup, v.Name)
	}

	for _, v := range m.ListAzureVirtualNetworkGatewayConnections(ctx, rg) { //nolint:gocritic // rangeValCopy: a few connections
		m.DeleteAzureVirtualNetworkGatewayConnection(ctx, v.ResourceGroup, v.Name)
	}

	for _, v := range m.ListAzureVirtualNetworkGateways(ctx, rg) { //nolint:gocritic // rangeValCopy: a few gateways
		m.DeleteAzureVirtualNetworkGateway(ctx, v.ResourceGroup, v.Name)
	}

	for _, v := range m.ListAzureLocalNetworkGateways(ctx, rg) {
		m.DeleteAzureLocalNetworkGateway(ctx, v.ResourceGroup, v.Name)
	}

	for _, v := range m.ListAzurePrivateEndpoints(ctx, rg) { //nolint:gocritic // rangeValCopy: a few endpoints
		m.DeleteAzurePrivateEndpoint(ctx, v.ResourceGroup, v.Name)
	}

	for _, v := range m.ListAzurePrivateLinkServices(ctx, rg) { //nolint:gocritic // rangeValCopy: a few services
		m.DeleteAzurePrivateLinkService(ctx, v.ResourceGroup, v.Name)
	}

	for _, t := range resourceTypes() {
		for _, v := range m.ListAzureNetworkResources(ctx, t, rg) {
			_ = m.DeleteAzureNetworkResource(ctx, t, v.ResourceGroup, v.Name)
		}
	}
}

// AllNetworkResources returns the network watchers, DDoS plans, virtual WANs, IP
// groups and service endpoint policies, for the resource inventory.
func (m *Mock) AllNetworkResources() []driver.AzureNetworkResource {
	return m.azureNetResources.SortedValues()
}

// taggedID is the ARM id of a resource whose group and name are in its tags, or
// "" when it was not created through ARM.
func (m *Mock) taggedID(ctx context.Context, sub string, tags map[string]string, groupTag, nameTag, kind string) string {
	rg, name := tags[groupTag], tags[nameTag]
	if rg == "" || name == "" {
		return ""
	}

	return m.resourceID(scope.WithSubscription(ctx, sub), rg, kind, name)
}

func (m *Mock) vnetID(ctx context.Context, id string) string {
	v, ok := m.vpcs.Get(id)
	if !ok {
		return ""
	}

	return m.taggedID(ctx, v.Subscription, v.Tags, armVNetRGTag, armVNetNameTag, "virtualNetworks")
}

func (m *Mock) subnetID(ctx context.Context, id string) string {
	s, ok := m.subnets.Get(id)
	if !ok || s.Tags[armSubnetNameTag] == "" {
		return ""
	}

	return containers.ChildID(m.vnetID(ctx, s.VPCID), "subnets", s.Tags[armSubnetNameTag])
}

func (m *Mock) nsgID(ctx context.Context, id string) string {
	sg, ok := m.securityGroups.Get(id)
	if !ok {
		return ""
	}

	return m.taggedID(ctx, sg.Subscription, sg.Tags, tagNSGGroup, tagNSGName, "networkSecurityGroups")
}

func (m *Mock) routeTableID(ctx context.Context, id string) string {
	rt, ok := m.routeTables.Get(id)
	if !ok {
		return ""
	}

	return m.taggedID(ctx, rt.Subscription, rt.Tags, tagRouteTableGroup, armRouteTableNameTag, "routeTables")
}

func (m *Mock) natGatewayID(ctx context.Context, id string) string {
	n, ok := m.natGateways.Get(id)
	if !ok {
		return ""
	}

	return m.taggedID(ctx, n.Subscription, n.Tags, tagNATGatewayGroup, tagNATGatewayName, "natGateways")
}

func (m *Mock) publicIPID(ctx context.Context, id string) string {
	e, ok := m.eips.Get(id)
	if !ok {
		return ""
	}

	return m.taggedID(ctx, e.Subscription, e.Tags, tagPublicIPGroup, tagPublicIPName, "publicIPAddresses")
}
