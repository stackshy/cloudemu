package vnet

import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

var _ driver.AzureNetworkLookup = (*Mock)(nil)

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
func (m *Mock) FindAzureVNet(_ context.Context, resourceGroup, name string) (*driver.VPCInfo, error) {
	return find(m.vpcs, "virtualNetwork", name, func(v *vpcData) bool {
		return v.Tags[armVNetNameTag] == name && inGroup(v.Tags[armVNetRGTag], resourceGroup)
	}, toVPCInfo)
}

// FindAzureSubnet implements driver.AzureNetworkLookup.
func (m *Mock) FindAzureSubnet(_ context.Context, vnetID, name string) (*driver.SubnetInfo, error) {
	return find(m.subnets, "subnet", name, func(s *subnetData) bool {
		return s.VPCID == vnetID && s.Tags[armSubnetNameTag] == name
	}, toSubnetInfo)
}

// FindAzureNSG implements driver.AzureNetworkLookup.
func (m *Mock) FindAzureNSG(_ context.Context, resourceGroup, name string) (*driver.SecurityGroupInfo, error) {
	return find(m.securityGroups, "networkSecurityGroup", name, func(g *sgData) bool {
		return g.Tags[tagNSGName] == name && inGroup(g.Tags[tagNSGGroup], resourceGroup)
	}, toSGInfo)
}

// FindAzureRouteTable implements driver.AzureNetworkLookup.
func (m *Mock) FindAzureRouteTable(_ context.Context, resourceGroup, name string) (*driver.RouteTable, error) {
	return find(m.routeTables, "routeTable", name, func(t *routeTableData) bool {
		return t.Tags[armRouteTableNameTag] == name && inGroup(t.Tags[tagRouteTableGroup], resourceGroup)
	}, toRouteTableInfo)
}

// FindAzurePublicIP implements driver.AzureNetworkLookup.
func (m *Mock) FindAzurePublicIP(_ context.Context, resourceGroup, name string) (*driver.ElasticIP, error) {
	return find(m.eips, "publicIPAddress", name, func(e *eipData) bool {
		return e.Tags[tagPublicIPName] == name && (resourceGroup == "" || e.Tags[tagPublicIPGroup] == resourceGroup)
	}, toEIPInfo)
}

// FindAzureNATGateway implements driver.AzureNetworkLookup.
func (m *Mock) FindAzureNATGateway(_ context.Context, resourceGroup, name string) (*driver.NATGateway, error) {
	return find(m.natGateways, "natGateway", name, func(n *natGatewayData) bool {
		return n.Tags[tagNATGatewayName] == name && (resourceGroup == "" || n.Tags[tagNATGatewayGroup] == resourceGroup)
	}, toNATGatewayInfo)
}
