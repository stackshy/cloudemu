package vnet

import (
	"cmp"
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	providerNamespace = "Microsoft.Network"

	// operationLocation is the location in the poll URL of a delete, and of a
	// PUT whose resource has no location.
	operationLocation = "eastus"
)

// The describe functions of the methods marked //cloudemu:operation: the
// operation ARM answers each call with.

// putOperation describes the PUT of a resource in location. A resource whose
// driver call does not know it, such as a new virtual network, is in the
// region of the request.
func (m *Mock) putOperation(ctx context.Context, location, target string) opdriver.Start {
	req, _ := scope.FromContext(ctx)
	loc := cmp.Or(location, req.Region, operationLocation)

	return opdriver.ARMStart(m.operationPath(ctx, strings.ToLower(strings.ReplaceAll(loc, " ", ""))),
		providerNamespace, "createOrUpdate", target)
}

// deleteOperation describes a delete, which ARM accepts with 202 and one URL
// in Azure-AsyncOperation and Location.
func (m *Mock) deleteOperation(ctx context.Context, target string) opdriver.Start {
	path := m.operationPath(ctx, operationLocation)
	s := opdriver.ARMStart(path, providerNamespace, "delete", target)
	s.ResultPath = path

	return s
}

func (m *Mock) operationPath(ctx context.Context, location string) string {
	return idgen.AzureOperationPath(scope.SubscriptionOr(ctx, m.opts.AccountID), location, providerNamespace, idgen.UUID())
}

func (m *Mock) resourceID(ctx context.Context, rg, resourceType, name string) string {
	return idgen.AzureID(scope.SubscriptionOr(ctx, m.opts.AccountID), rg, providerNamespace, resourceType, name)
}

// vnetLocation is the location of the virtual network id, "" when it has
// none.
func (m *Mock) vnetLocation(id string) string {
	meta, _ := m.azureVNetMeta.Get(id)

	return meta.Location
}

func (m *Mock) subnetLocation(id string) string {
	sub, ok := m.subnets.Get(id)
	if !ok {
		return ""
	}

	return m.vnetLocation(sub.VPCID)
}

func (m *Mock) endpointLocation(ctx context.Context, rg, name string) string {
	pe, _ := m.azurePrivateEndpoints.Get(m.endpointKey(ctx, rg, name))

	return pe.Location
}

func (m *Mock) createVPCOperation(ctx context.Context, _ driver.VPCConfig, out *driver.VPCInfo) (opdriver.Start, bool) {
	return m.putOperation(ctx, "", out.ID), true
}

func (m *Mock) putAzureVNetMetadataOperation(ctx context.Context, id string, meta driver.AzureVNetMetadata) (opdriver.Start, bool) {
	return m.putOperation(ctx, meta.Location, id), true
}

func (m *Mock) createSubnetOperation(ctx context.Context, _ driver.SubnetConfig, out *driver.SubnetInfo) (opdriver.Start, bool) {
	return m.putOperation(ctx, m.vnetLocation(out.VPCID), out.ID), true
}

func (m *Mock) updateSubnetCIDROperation(ctx context.Context, id, _ string) (opdriver.Start, bool) {
	return m.putOperation(ctx, m.subnetLocation(id), id), true
}

func (m *Mock) createSecurityGroupOperation(
	ctx context.Context, _ driver.SecurityGroupConfig, out *driver.SecurityGroupInfo,
) (opdriver.Start, bool) {
	return m.putOperation(ctx, "", out.ID), true
}

func (m *Mock) putAzureNSGMetadataOperation(ctx context.Context, id string, meta driver.AzureNSGMetadata) (opdriver.Start, bool) {
	return m.putOperation(ctx, meta.Location, id), true
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) upsertAzureNSGRuleOperation(
	ctx context.Context, id string, rule driver.AzureNSGRule, out driver.AzureNSGMetadata,
) (opdriver.Start, bool) {
	return m.putOperation(ctx, out.Location, id+"/securityRules/"+rule.Name), true
}

func (m *Mock) createRouteTableOperation(
	ctx context.Context, _ driver.RouteTableConfig, out *driver.RouteTable,
) (opdriver.Start, bool) {
	return m.putOperation(ctx, "", out.ID), true
}

func (m *Mock) putAzureRouteTableMetadataOperation(
	ctx context.Context, id string, meta driver.AzureRouteTableMetadata,
) (opdriver.Start, bool) {
	return m.putOperation(ctx, meta.Location, id), true
}

func (m *Mock) upsertAzureRouteOperation(
	ctx context.Context, id string, route driver.AzureRoute, out driver.AzureRouteTableMetadata,
) (opdriver.Start, bool) {
	return m.putOperation(ctx, out.Location, id+"/routes/"+route.Name), true
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) upsertAzureVNetPeeringOperation(
	ctx context.Context, vnetID string, _, out driver.AzureVNetPeering,
) (opdriver.Start, bool) {
	return m.putOperation(ctx, m.vnetLocation(vnetID), vnetID+"/virtualNetworkPeerings/"+out.Name), true
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) allocateAddressOperation(ctx context.Context, _ driver.ElasticIPConfig, out *driver.ElasticIP) (opdriver.Start, bool) {
	return m.putOperation(ctx, out.Location, out.AllocationID), true
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) updateAzurePublicIPOperation(
	ctx context.Context, allocationID string, cfg driver.ElasticIPConfig,
) (opdriver.Start, bool) {
	return m.putOperation(ctx, cfg.Location, allocationID), true
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) createNATGatewayOperation(
	ctx context.Context, cfg driver.NATGatewayConfig, out *driver.NATGateway,
) (opdriver.Start, bool) {
	return m.putOperation(ctx, cfg.Location, out.ID), true
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) updateAzureNATGatewayOperation(ctx context.Context, id string, cfg driver.NATGatewayConfig) (opdriver.Start, bool) {
	return m.putOperation(ctx, cfg.Location, id), true
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) putAzureVirtualNetworkGatewayOperation(
	ctx context.Context, _, out driver.AzureVirtualNetworkGateway,
) (opdriver.Start, bool) {
	return m.putOperation(ctx, out.Location, m.resourceID(ctx, out.ResourceGroup, "virtualNetworkGateways", out.Name)), true
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) putAzureLocalNetworkGatewayOperation(
	ctx context.Context, _, out driver.AzureLocalNetworkGateway,
) (opdriver.Start, bool) {
	return m.putOperation(ctx, out.Location, m.resourceID(ctx, out.ResourceGroup, "localNetworkGateways", out.Name)), true
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) putAzureVirtualNetworkGatewayConnectionOperation(
	ctx context.Context, _, out driver.AzureVirtualNetworkGatewayConnection,
) (opdriver.Start, bool) {
	return m.putOperation(ctx, out.Location, m.resourceID(ctx, out.ResourceGroup, "connections", out.Name)), true
}

func (m *Mock) createOrUpdateNetworkInterfaceOperation(
	ctx context.Context, _, _ string, _ driver.AzureNICConfig, out *driver.AzureNIC,
) (opdriver.Start, bool) {
	return m.putOperation(ctx, out.Location, m.resourceID(ctx, out.ResourceGroup, "networkInterfaces", out.Name)), true
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) putAzurePrivateEndpointOperation(ctx context.Context, _, out driver.AzurePrivateEndpoint) (opdriver.Start, bool) {
	return m.putOperation(ctx, out.Location, m.resourceID(ctx, out.ResourceGroup, "privateEndpoints", out.Name)), true
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) putAzurePrivateLinkServiceOperation(ctx context.Context, _, out driver.AzurePrivateLinkService) (opdriver.Start, bool) {
	return m.putOperation(ctx, out.Location, m.resourceID(ctx, out.ResourceGroup, "privateLinkServices", out.Name)), true
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) putAzurePublicIPPrefixOperation(ctx context.Context, _, out driver.AzurePublicIPPrefix) (opdriver.Start, bool) {
	return m.putOperation(ctx, out.Location, m.resourceID(ctx, out.ResourceGroup, "publicIPPrefixes", out.Name)), true
}

func (m *Mock) putAzureApplicationSecurityGroupOperation(
	ctx context.Context, _, out driver.AzureApplicationSecurityGroup,
) (opdriver.Start, bool) {
	return m.putOperation(ctx, out.Location, m.resourceID(ctx, out.ResourceGroup, "applicationSecurityGroups", out.Name)), true
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) putAzureNetworkResourceOperation(
	ctx context.Context, _, out driver.AzureNetworkResource, _ bool,
) (opdriver.Start, bool) {
	return m.putOperation(ctx, out.Location, m.resourceID(ctx, out.ResourceGroup, out.Type, out.Name)), true
}

func (m *Mock) putAzurePrivateDNSZoneGroupOperation(
	ctx context.Context, resourceGroup, endpoint string, _, out driver.AzurePrivateDNSZoneGroup, _ bool,
) (opdriver.Start, bool) {
	target := m.resourceID(ctx, resourceGroup, "privateEndpoints", endpoint) + "/privateDnsZoneGroups/" + out.Name

	return m.putOperation(ctx, m.endpointLocation(ctx, resourceGroup, endpoint), target), true
}

func (m *Mock) deleteVPCOperation(ctx context.Context, id string) (opdriver.Start, bool) {
	return m.deleteOperation(ctx, id), true
}

func (m *Mock) deleteSubnetOperation(ctx context.Context, id string) (opdriver.Start, bool) {
	return m.deleteOperation(ctx, id), true
}

func (m *Mock) deleteSecurityGroupOperation(ctx context.Context, id string) (opdriver.Start, bool) {
	return m.deleteOperation(ctx, id), true
}

func (m *Mock) deleteRouteTableOperation(ctx context.Context, id string) (opdriver.Start, bool) {
	return m.deleteOperation(ctx, id), true
}

func (m *Mock) deleteNATGatewayOperation(ctx context.Context, id string) (opdriver.Start, bool) {
	return m.deleteOperation(ctx, id), true
}

func (m *Mock) deleteAzureRouteOperation(ctx context.Context, id, routeName string) (opdriver.Start, bool) {
	return m.deleteOperation(ctx, id+"/routes/"+routeName), true
}

func (m *Mock) deleteAzureNSGRuleOperation(ctx context.Context, id, ruleName string) (opdriver.Start, bool) {
	return m.deleteOperation(ctx, id+"/securityRules/"+ruleName), true
}

func (m *Mock) deleteAzureVNetPeeringOperation(ctx context.Context, vnetID, peeringName string) (opdriver.Start, bool) {
	return m.deleteOperation(ctx, vnetID+"/virtualNetworkPeerings/"+peeringName), true
}

func (m *Mock) releaseAddressOperation(ctx context.Context, allocationID string) (opdriver.Start, bool) {
	return m.deleteOperation(ctx, allocationID), true
}

func (m *Mock) deleteAzureVirtualNetworkGatewayOperation(
	ctx context.Context, resourceGroup, name string, existed bool,
) (opdriver.Start, bool) {
	return m.deleteOperation(ctx, m.resourceID(ctx, resourceGroup, "virtualNetworkGateways", name)), existed
}

func (m *Mock) deleteAzureLocalNetworkGatewayOperation(
	ctx context.Context, resourceGroup, name string, existed bool,
) (opdriver.Start, bool) {
	return m.deleteOperation(ctx, m.resourceID(ctx, resourceGroup, "localNetworkGateways", name)), existed
}

func (m *Mock) deleteAzureVirtualNetworkGatewayConnectionOperation(
	ctx context.Context, resourceGroup, name string, existed bool,
) (opdriver.Start, bool) {
	return m.deleteOperation(ctx, m.resourceID(ctx, resourceGroup, "connections", name)), existed
}

func (m *Mock) deleteAzurePrivateEndpointOperation(
	ctx context.Context, resourceGroup, name string, existed bool,
) (opdriver.Start, bool) {
	return m.deleteOperation(ctx, m.resourceID(ctx, resourceGroup, "privateEndpoints", name)), existed
}

func (m *Mock) deleteAzurePrivateLinkServiceOperation(
	ctx context.Context, resourceGroup, name string, existed bool,
) (opdriver.Start, bool) {
	return m.deleteOperation(ctx, m.resourceID(ctx, resourceGroup, "privateLinkServices", name)), existed
}

func (m *Mock) deleteAzurePublicIPPrefixOperation(
	ctx context.Context, resourceGroup, name string, existed bool,
) (opdriver.Start, bool) {
	return m.deleteOperation(ctx, m.resourceID(ctx, resourceGroup, "publicIPPrefixes", name)), existed
}

func (m *Mock) deleteAzureApplicationSecurityGroupOperation(
	ctx context.Context, resourceGroup, name string, existed bool,
) (opdriver.Start, bool) {
	return m.deleteOperation(ctx, m.resourceID(ctx, resourceGroup, "applicationSecurityGroups", name)), existed
}

func (m *Mock) deleteNetworkInterfaceOperation(ctx context.Context, resourceGroup, name string) (opdriver.Start, bool) {
	return m.deleteOperation(ctx, m.resourceID(ctx, resourceGroup, "networkInterfaces", name)), true
}

func (m *Mock) deleteAzureNetworkResourceOperation(
	ctx context.Context, resourceType, resourceGroup, name string,
) (opdriver.Start, bool) {
	return m.deleteOperation(ctx, m.resourceID(ctx, resourceGroup, resourceType, name)), true
}

func (m *Mock) deleteAzurePrivateDNSZoneGroupOperation(
	ctx context.Context, resourceGroup, endpoint, name string,
) (opdriver.Start, bool) {
	return m.deleteOperation(ctx, m.resourceID(ctx, resourceGroup, "privateEndpoints", endpoint)+"/privateDnsZoneGroups/"+name), true
}
