package vnet

import (
	"context"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

var (
	_ driver.AzureNetworkLookup      = (*Mock)(nil)
	_ driver.AzureNetworkChildLookup = (*Mock)(nil)
)

// find returns the first record of store that match accepts, or NotFound with
// the resource type and name.
func find[T, R any](store *memstore.Store[T], resourceType, name string, match func(T) bool, toInfo func(T) R) (*R, error) {
	for _, v := range store.SortedValues() {
		if match(v) {
			info := toInfo(v)

			return &info, nil
		}
	}

	return nil, cerrors.Newf(cerrors.NotFound, "%s %s not found", resourceType, name)
}

// inGroup reports whether a resource of group have is in group want. An empty
// want is every group.
func inGroup(have, want string) bool {
	return want == "" || strings.EqualFold(have, want)
}

// FindAzureVNet implements driver.AzureNetworkLookup.
func (m *Mock) FindAzureVNet(ctx context.Context, resourceGroup, name string) (*driver.VPCInfo, error) {
	return find(m.vpcs, "virtualNetwork", name, func(v *vpcData) bool {
		return scope.Lists(ctx, v.Subscription) && v.Tags[armVNetNameTag] == name && inGroup(v.Tags[armVNetRGTag], resourceGroup)
	}, toVPCInfo)
}

// FindAzureVNetByID implements driver.AzureNetworkLookup.
func (m *Mock) FindAzureVNetByID(_ context.Context, id string) (*driver.VPCInfo, error) {
	if ref, ok := driver.ParseAzureResourceID(id); ok && ref.Child == "" && strings.EqualFold(ref.Type, "virtualNetworks") {
		if v, found := m.vnetByID(id); found {
			info := toVPCInfo(v)

			return &info, nil
		}
	}

	return nil, cerrors.Newf(cerrors.NotFound, "virtualNetwork %s not found", id)
}

// FindAzureSubnet implements driver.AzureNetworkLookup.
func (m *Mock) FindAzureSubnet(_ context.Context, vnetID, name string) (*driver.SubnetInfo, error) {
	return find(m.subnets, "subnet", name, func(s *subnetData) bool {
		return s.VPCID == vnetID && s.Tags[armSubnetNameTag] == name
	}, toSubnetInfo)
}

// FindAzureNSG implements driver.AzureNetworkLookup.
func (m *Mock) FindAzureNSG(ctx context.Context, resourceGroup, name string) (*driver.SecurityGroupInfo, error) {
	return find(m.securityGroups, "networkSecurityGroup", name, func(g *sgData) bool {
		return scope.Lists(ctx, g.Subscription) && g.Tags[tagNSGName] == name && inGroup(g.Tags[tagNSGGroup], resourceGroup)
	}, toSGInfo)
}

// FindAzureRouteTable implements driver.AzureNetworkLookup.
func (m *Mock) FindAzureRouteTable(ctx context.Context, resourceGroup, name string) (*driver.RouteTable, error) {
	return find(m.routeTables, "routeTable", name, func(t *routeTableData) bool {
		return scope.Lists(ctx, t.Subscription) && t.Tags[armRouteTableNameTag] == name && inGroup(t.Tags[tagRouteTableGroup], resourceGroup)
	}, toRouteTableInfo)
}

// FindAzurePublicIP implements driver.AzureNetworkLookup.
func (m *Mock) FindAzurePublicIP(ctx context.Context, resourceGroup, name string) (*driver.ElasticIP, error) {
	return find(m.eips, "publicIPAddress", name, func(e *eipData) bool {
		return scope.Lists(ctx, e.Subscription) && e.Tags[tagPublicIPName] == name &&
			(resourceGroup == "" || e.Tags[tagPublicIPGroup] == resourceGroup)
	}, toEIPInfo)
}

// FindAzureNATGateway implements driver.AzureNetworkLookup.
func (m *Mock) FindAzureNATGateway(ctx context.Context, resourceGroup, name string) (*driver.NATGateway, error) {
	return find(m.natGateways, "natGateway", name, func(n *natGatewayData) bool {
		return scope.Lists(ctx, n.Subscription) && n.Tags[tagNATGatewayName] == name &&
			(resourceGroup == "" || n.Tags[tagNATGatewayGroup] == resourceGroup)
	}, toNATGatewayInfo)
}

// foundNamed refuses a resource addressed by group and name that was not found.
func foundNamed(found bool, kind, name string) error {
	if found {
		return nil
	}

	return cerrors.NewReasonf(cerrors.NotFound, driver.AzureReasonNotFound, "%s %s not found", kind, name)
}

// findChild returns a copy of the item match accepts, or NotFound.
func findChild[T any](items []T, kind, name string, match func(*T) bool) (*T, error) {
	i := slices.IndexFunc(items, func(v T) bool { return match(&v) })
	if i < 0 {
		return nil, cerrors.Newf(cerrors.NotFound, "%s %s not found", kind, name)
	}

	out := items[i]

	return &out, nil
}

// FindAzureVNetPeering implements driver.AzureNetworkChildLookup.
//
//cloudemu:name GetAzureVNetPeering
func (m *Mock) FindAzureVNetPeering(ctx context.Context, vnetID, name string) (*driver.AzureVNetPeering, error) {
	return findChild(m.ListAzureVNetPeerings(ctx, vnetID), "virtual network peering", name,
		func(p *driver.AzureVNetPeering) bool { return p.Name == name })
}

// FindAzureRoute implements driver.AzureNetworkChildLookup.
//
//cloudemu:name GetAzureRouteTableMetadata
func (m *Mock) FindAzureRoute(ctx context.Context, routeTableID, name string) (*driver.AzureRoute, error) {
	meta, _ := m.GetAzureRouteTableMetadata(ctx, routeTableID)

	return findChild(meta.Routes, "route", name, func(r *driver.AzureRoute) bool { return r.Name == name })
}

// FindAzureNSGRule implements driver.AzureNetworkChildLookup.
//
//cloudemu:name GetAzureNSGMetadata
func (m *Mock) FindAzureNSGRule(ctx context.Context, nsgID, name string) (*driver.AzureNSGRule, error) {
	meta, _ := m.GetAzureNSGMetadata(ctx, nsgID)

	return findChild(meta.SecurityRules, "security rule", name, func(r *driver.AzureNSGRule) bool { return r.Name == name })
}

// FindAzureDefaultNSGRule implements driver.AzureNetworkChildLookup.
func (m *Mock) FindAzureDefaultNSGRule(_ context.Context, nsgID, name string) (*driver.AzureNSGRule, error) {
	nsg, ok := m.securityGroups.Get(nsgID)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "networkSecurityGroup %s not found", nsgID)
	}

	rule, err := findChild(driver.AzureDefaultNSGRules(), "default security rule", name,
		func(r *driver.AzureNSGRule) bool { return strings.EqualFold(r.Name, name) })
	if err != nil {
		return nil, cerrors.NewReasonf(cerrors.NotFound, driver.AzureReasonNotFound,
			"Default security rule %s not found in network security group %s.", name, nsg.Tags[tagNSGName])
	}

	return rule, nil
}

// FindAzureNICIPConfig implements driver.AzureNetworkChildLookup.
//
//cloudemu:name GetNetworkInterface
func (m *Mock) FindAzureNICIPConfig(ctx context.Context, resourceGroup, nic, name string) (*driver.AzureNIC, error) {
	out, err := m.GetNetworkInterface(ctx, resourceGroup, nic)
	if err != nil {
		return nil, err
	}

	i := slices.IndexFunc(out.IPConfigs, func(c driver.AzureIPConfig) bool { return strings.EqualFold(c.Name, name) })
	if i < 0 {
		return nil, cerrors.Newf(cerrors.NotFound, "ipConfiguration '%s' of network interface '%s' not found", name, nic)
	}

	out.IPConfigs = out.IPConfigs[i : i+1]

	return out, nil
}
