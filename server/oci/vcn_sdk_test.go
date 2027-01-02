package oci_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/core"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	ociprovider "github.com/stackshy/cloudemu/v2/providers/oci"
	ociserver "github.com/stackshy/cloudemu/v2/server/oci"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// sdkNet is the SDK's networking client on a full OCI server, with a
// compartment of its own.
type sdkNet struct {
	core.VirtualNetworkClient
	host        string
	compartment *string
}

func newSDKNet(t *testing.T) sdkNet {
	t.Helper()

	host := newSDKHost(t)

	network, err := core.NewVirtualNetworkClientWithConfigurationProvider(sdkConfig(t))
	require.NoError(t, err)

	network.Host = host

	home := createSDKCompartment(t, newSDKIdentity(t, host), config.DefaultTenancyOCID, "net-"+t.Name())

	return sdkNet{VirtualNetworkClient: network, host: host, compartment: home.Id}
}

func (n sdkNet) vcn(t *testing.T, cidr string) core.Vcn {
	t.Helper()

	created, err := n.CreateVcn(context.Background(), core.CreateVcnRequest{
		CreateVcnDetails: core.CreateVcnDetails{
			CompartmentId: n.compartment, CidrBlock: common.String(cidr), DisplayName: common.String("sdk-vcn"),
			DnsLabel: common.String("sdkvcn"), FreeformTags: map[string]string{"env": "sdk"},
		},
		RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)

	return created.Vcn
}

func (n sdkNet) subnet(t *testing.T, vcnID *string, cidr string) core.Subnet {
	t.Helper()

	created, err := n.CreateSubnet(context.Background(), core.CreateSubnetRequest{
		CreateSubnetDetails: core.CreateSubnetDetails{
			CompartmentId: n.compartment, VcnId: vcnID, CidrBlock: common.String(cidr),
			DisplayName: common.String("sdk-subnet"), DnsLabel: common.String("sdksub"),
			ProhibitPublicIpOnVnic: common.Bool(false),
		},
		RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)

	return created.Subnet
}

func TestVCNSDKRoundTrip(t *testing.T) {
	n := newSDKNet(t)
	ctx := context.Background()

	vcn := n.vcn(t, "10.0.0.0/16")
	assert.Equal(t, *n.compartment, *vcn.CompartmentId)
	assert.Equal(t, "10.0.0.0/16", *vcn.CidrBlock)
	assert.Equal(t, []string{"10.0.0.0/16"}, vcn.CidrBlocks)
	assert.Equal(t, "sdkvcn.oraclevcn.com", *vcn.VcnDomainName)
	assert.Equal(t, core.VcnLifecycleStateAvailable, vcn.LifecycleState)
	assert.Equal(t, map[string]string{"env": "sdk"}, vcn.FreeformTags)
	assert.NotNil(t, vcn.DefinedTags)
	assertRecent(t, vcn.TimeCreated)

	// The default resources the VCN names must exist.
	rt, err := n.GetRouteTable(ctx, core.GetRouteTableRequest{RtId: vcn.DefaultRouteTableId, RequestMetadata: sdkMeta})
	require.NoError(t, err)
	assert.Equal(t, *vcn.Id, *rt.VcnId)

	_, err = n.GetSecurityList(ctx, core.GetSecurityListRequest{
		SecurityListId: vcn.DefaultSecurityListId, RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)

	_, err = n.GetDhcpOptions(ctx, core.GetDhcpOptionsRequest{DhcpId: vcn.DefaultDhcpOptionsId, RequestMetadata: sdkMeta})
	require.NoError(t, err)

	_, err = n.UpdateVcn(ctx, core.UpdateVcnRequest{
		VcnId: vcn.Id, UpdateVcnDetails: core.UpdateVcnDetails{DisplayName: common.String("renamed")},
		RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)

	added, err := n.AddVcnCidr(ctx, core.AddVcnCidrRequest{
		VcnId: vcn.Id, AddVcnCidrDetails: core.AddVcnCidrDetails{CidrBlock: common.String("10.1.0.0/16")},
		RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	assert.NotNil(t, added.OpcWorkRequestId)

	got, err := n.GetVcn(ctx, core.GetVcnRequest{VcnId: vcn.Id, RequestMetadata: sdkMeta})
	require.NoError(t, err)
	assert.Equal(t, "renamed", *got.DisplayName)
	assert.Equal(t, []string{"10.0.0.0/16", "10.1.0.0/16"}, got.CidrBlocks)
	assert.Equal(t, map[string]string{"env": "sdk"}, got.FreeformTags)

	listed, err := n.ListVcns(ctx, core.ListVcnsRequest{
		CompartmentId: n.compartment, DisplayName: common.String("renamed"),
		LifecycleState: core.VcnLifecycleStateAvailable, RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	require.Len(t, listed.Items, 1)
	assert.Equal(t, *vcn.Id, *listed.Items[0].Id)

	removed, err := n.RemoveVcnCidr(ctx, core.RemoveVcnCidrRequest{
		VcnId: vcn.Id, RemoveVcnCidrDetails: core.RemoveVcnCidrDetails{CidrBlock: common.String("10.1.0.0/16")},
		RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	assert.NotNil(t, removed.OpcWorkRequestId)

	_, err = n.DeleteVcn(ctx, core.DeleteVcnRequest{VcnId: vcn.Id, RequestMetadata: sdkMeta})
	require.NoError(t, err)

	_, err = n.GetVcn(ctx, core.GetVcnRequest{VcnId: vcn.Id, RequestMetadata: sdkMeta})
	assertSDKNotFound(t, err)
}

func TestVCNSDKSubnetRoundTrip(t *testing.T) {
	n := newSDKNet(t)
	ctx := context.Background()
	vcn := n.vcn(t, "10.0.0.0/16")

	subnet := n.subnet(t, vcn.Id, "10.0.1.0/24")
	domain := common.String("sdksub.sdkvcn.oraclevcn.com")
	assert.Equal(t, domain, subnet.SubnetDomainName)
	assert.Equal(t, *vcn.Id, *subnet.VcnId)
	assert.Equal(t, "10.0.1.0/24", *subnet.CidrBlock)
	assert.Equal(t, "10.0.1.1", *subnet.VirtualRouterIp)
	assert.Equal(t, *vcn.DefaultRouteTableId, *subnet.RouteTableId)
	assert.Equal(t, *vcn.DefaultDhcpOptionsId, *subnet.DhcpOptionsId)
	assert.Equal(t, []string{*vcn.DefaultSecurityListId}, subnet.SecurityListIds)
	assert.False(t, *subnet.ProhibitPublicIpOnVnic)
	assert.Equal(t, core.SubnetLifecycleStateAvailable, subnet.LifecycleState)
	assertRecent(t, subnet.TimeCreated)

	_, err := n.UpdateSubnet(ctx, core.UpdateSubnetRequest{
		SubnetId: subnet.Id, UpdateSubnetDetails: core.UpdateSubnetDetails{DisplayName: common.String("renamed")},
		RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)

	got, err := n.GetSubnet(ctx, core.GetSubnetRequest{SubnetId: subnet.Id, RequestMetadata: sdkMeta})
	require.NoError(t, err)
	assert.Equal(t, "renamed", *got.DisplayName)
	assert.Equal(t, domain, got.SubnetDomainName)

	listed, err := n.ListSubnets(ctx, core.ListSubnetsRequest{
		CompartmentId: n.compartment, VcnId: vcn.Id, RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	require.Len(t, listed.Items, 1)
	assert.Equal(t, domain, listed.Items[0].SubnetDomainName)

	_, err = n.DeleteVcn(ctx, core.DeleteVcnRequest{VcnId: vcn.Id, RequestMetadata: sdkMeta})
	svcErr, ok := common.IsServiceError(err)
	require.True(t, ok, "got %v", err)
	assert.Equal(t, 409, svcErr.GetHTTPStatusCode(), "a VCN with a subnet cannot be deleted")

	_, err = n.DeleteSubnet(ctx, core.DeleteSubnetRequest{SubnetId: subnet.Id, RequestMetadata: sdkMeta})
	require.NoError(t, err)

	_, err = n.GetSubnet(ctx, core.GetSubnetRequest{SubnetId: subnet.Id, RequestMetadata: sdkMeta})
	assertSDKNotFound(t, err)
}

// TestVCNSDKOneInternetGateway: a VCN takes only one internet gateway, and a
// refused create leaves no gateway behind.
func TestVCNSDKOneInternetGateway(t *testing.T) {
	n := newSDKNet(t)
	ctx := context.Background()
	single, other := n.vcn(t, "10.0.0.0/16"), n.vcn(t, "10.1.0.0/16")

	create := func(vcn core.Vcn) error {
		_, err := n.CreateInternetGateway(ctx, core.CreateInternetGatewayRequest{
			CreateInternetGatewayDetails: core.CreateInternetGatewayDetails{
				CompartmentId: n.compartment, VcnId: vcn.Id, IsEnabled: common.Bool(true),
			},
			RequestMetadata: sdkMeta,
		})

		return err
	}

	require.NoError(t, create(single))

	err := create(single)
	svcErr, ok := common.IsServiceError(err)
	require.True(t, ok, "got %v", err)
	assert.Equal(t, 409, svcErr.GetHTTPStatusCode())
	assert.Equal(t, "IncorrectState", svcErr.GetCode())

	require.NoError(t, create(other))

	listed, err := n.ListInternetGateways(ctx, core.ListInternetGatewaysRequest{
		CompartmentId: n.compartment, RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	assert.Len(t, listed.Items, 2)
}

func TestVCNSDKRoutingRoundTrip(t *testing.T) {
	n := newSDKNet(t)
	ctx := context.Background()
	vcn := n.vcn(t, "10.0.0.0/16")

	igw, err := n.CreateInternetGateway(ctx, core.CreateInternetGatewayRequest{
		CreateInternetGatewayDetails: core.CreateInternetGatewayDetails{
			CompartmentId: n.compartment, VcnId: vcn.Id, IsEnabled: common.Bool(true),
		},
		RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	assert.True(t, *igw.IsEnabled)
	assert.Equal(t, core.InternetGatewayLifecycleStateAvailable, igw.LifecycleState)
	assertRecent(t, igw.TimeCreated)

	nat, err := n.CreateNatGateway(ctx, core.CreateNatGatewayRequest{
		CreateNatGatewayDetails: core.CreateNatGatewayDetails{CompartmentId: n.compartment, VcnId: vcn.Id},
		RequestMetadata:         sdkMeta,
	})
	require.NoError(t, err)
	assert.NotEmpty(t, *nat.NatIp)
	assert.False(t, *nat.BlockTraffic)
	assert.Equal(t, core.NatGatewayLifecycleStateAvailable, nat.LifecycleState)
	assertRecent(t, nat.TimeCreated)

	rule := func(dest string, target *string) core.RouteRule {
		return core.RouteRule{
			Destination: common.String(dest), DestinationType: core.RouteRuleDestinationTypeCidrBlock, NetworkEntityId: target,
		}
	}

	table, err := n.CreateRouteTable(ctx, core.CreateRouteTableRequest{
		CreateRouteTableDetails: core.CreateRouteTableDetails{
			CompartmentId: n.compartment, VcnId: vcn.Id, DisplayName: common.String("public"),
			RouteRules: []core.RouteRule{rule("0.0.0.0/0", igw.Id)},
		},
		RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	assert.Equal(t, core.RouteTableLifecycleStateAvailable, table.LifecycleState)
	assertRecent(t, table.TimeCreated)

	_, err = n.UpdateRouteTable(ctx, core.UpdateRouteTableRequest{
		RtId:                    table.Id,
		UpdateRouteTableDetails: core.UpdateRouteTableDetails{RouteRules: []core.RouteRule{rule("192.168.0.0/16", nat.Id)}},
		RequestMetadata:         sdkMeta,
	})
	require.NoError(t, err)

	got, err := n.GetRouteTable(ctx, core.GetRouteTableRequest{RtId: table.Id, RequestMetadata: sdkMeta})
	require.NoError(t, err)
	assert.Equal(t, "public", *got.DisplayName)
	require.Len(t, got.RouteRules, 1, "an update replaces the rules")
	assert.Equal(t, "192.168.0.0/16", *got.RouteRules[0].Destination)
	assert.Equal(t, core.RouteRuleDestinationTypeCidrBlock, got.RouteRules[0].DestinationType)
	assert.Equal(t, *nat.Id, *got.RouteRules[0].NetworkEntityId)

	_, err = n.DeleteRouteTable(ctx, core.DeleteRouteTableRequest{RtId: table.Id, RequestMetadata: sdkMeta})
	require.NoError(t, err)

	disabled, err := n.UpdateInternetGateway(ctx, core.UpdateInternetGatewayRequest{
		IgId: igw.Id, UpdateInternetGatewayDetails: core.UpdateInternetGatewayDetails{IsEnabled: common.Bool(false)},
		RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	assert.False(t, *disabled.IsEnabled)

	blocked, err := n.UpdateNatGateway(ctx, core.UpdateNatGatewayRequest{
		NatGatewayId: nat.Id, UpdateNatGatewayDetails: core.UpdateNatGatewayDetails{BlockTraffic: common.Bool(true)},
		RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	assert.True(t, *blocked.BlockTraffic)

	_, err = n.DeleteInternetGateway(ctx, core.DeleteInternetGatewayRequest{IgId: igw.Id, RequestMetadata: sdkMeta})
	require.NoError(t, err)

	_, err = n.DeleteNatGateway(ctx, core.DeleteNatGatewayRequest{NatGatewayId: nat.Id, RequestMetadata: sdkMeta})
	require.NoError(t, err)

	_, err = n.DeleteVcn(ctx, core.DeleteVcnRequest{VcnId: vcn.Id, RequestMetadata: sdkMeta})
	require.NoError(t, err)
}

// TestVCNSDKRoutedInternetGateway: the SDK gets 409 IncorrectState for a delete
// of a gateway that a route rule targets, and the gateway is as before.
func TestVCNSDKRoutedInternetGateway(t *testing.T) {
	n := newSDKNet(t)
	ctx := context.Background()
	vcn := n.vcn(t, "10.0.0.0/16")

	igw, err := n.CreateInternetGateway(ctx, core.CreateInternetGatewayRequest{
		CreateInternetGatewayDetails: core.CreateInternetGatewayDetails{
			CompartmentId: n.compartment, VcnId: vcn.Id, IsEnabled: common.Bool(true),
		},
		RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)

	table, err := n.CreateRouteTable(ctx, core.CreateRouteTableRequest{
		CreateRouteTableDetails: core.CreateRouteTableDetails{
			CompartmentId: n.compartment, VcnId: vcn.Id,
			RouteRules: []core.RouteRule{{
				Destination: common.String("0.0.0.0/0"), DestinationType: core.RouteRuleDestinationTypeCidrBlock, NetworkEntityId: igw.Id,
			}},
		},
		RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)

	remove := core.DeleteInternetGatewayRequest{IgId: igw.Id, RequestMetadata: sdkMeta}

	_, err = n.DeleteInternetGateway(ctx, remove)
	svcErr, ok := common.IsServiceError(err)
	require.True(t, ok, "%v", err)
	assert.Equal(t, http.StatusConflict, svcErr.GetHTTPStatusCode())
	assert.Equal(t, "IncorrectState", svcErr.GetCode())

	got, err := n.GetInternetGateway(ctx, core.GetInternetGatewayRequest{IgId: igw.Id, RequestMetadata: sdkMeta})
	require.NoError(t, err)
	assert.Equal(t, igw.InternetGateway, got.InternetGateway)

	_, err = n.UpdateRouteTable(ctx, core.UpdateRouteTableRequest{
		RtId:                    table.Id,
		UpdateRouteTableDetails: core.UpdateRouteTableDetails{RouteRules: []core.RouteRule{}},
		RequestMetadata:         sdkMeta,
	})
	require.NoError(t, err)

	_, err = n.DeleteInternetGateway(ctx, remove)
	require.NoError(t, err)
}

func TestVCNSDKServiceGatewayRoundTrip(t *testing.T) {
	n := newSDKNet(t)
	ctx := context.Background()
	vcn := n.vcn(t, "10.0.0.0/16")
	service := "ocid1.service.oc1.iad.sdk"

	created, err := n.CreateServiceGateway(ctx, core.CreateServiceGatewayRequest{
		CreateServiceGatewayDetails: core.CreateServiceGatewayDetails{
			CompartmentId: n.compartment, VcnId: vcn.Id,
			Services: []core.ServiceIdRequestDetails{{ServiceId: common.String(service)}},
		},
		RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	require.Len(t, created.Services, 1)
	assert.Equal(t, service, *created.Services[0].ServiceId)
	assert.False(t, *created.BlockTraffic)
	assert.Equal(t, core.ServiceGatewayLifecycleStateAvailable, created.LifecycleState)
	assertRecent(t, created.TimeCreated)

	update := func(details core.UpdateServiceGatewayDetails) {
		_, err := n.UpdateServiceGateway(ctx, core.UpdateServiceGatewayRequest{
			ServiceGatewayId: created.Id, UpdateServiceGatewayDetails: details, RequestMetadata: sdkMeta,
		})
		require.NoError(t, err)
	}

	blocked := func() bool {
		got, err := n.GetServiceGateway(ctx, core.GetServiceGatewayRequest{
			ServiceGatewayId: created.Id, RequestMetadata: sdkMeta,
		})
		require.NoError(t, err)

		return *got.BlockTraffic
	}

	update(core.UpdateServiceGatewayDetails{BlockTraffic: common.Bool(true)})
	assert.True(t, blocked())

	update(core.UpdateServiceGatewayDetails{DisplayName: common.String("renamed")})
	assert.True(t, blocked(), "an update without blockTraffic keeps it")

	update(core.UpdateServiceGatewayDetails{BlockTraffic: common.Bool(false)})
	assert.False(t, blocked())

	_, err = n.DeleteServiceGateway(ctx, core.DeleteServiceGatewayRequest{
		ServiceGatewayId: created.Id, RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
}

func TestVCNSDKSecurityListRoundTrip(t *testing.T) {
	n := newSDKNet(t)
	ctx := context.Background()
	vcn := n.vcn(t, "10.0.0.0/16")
	https := &core.PortRange{Min: common.Int(443), Max: common.Int(443)}

	created, err := n.CreateSecurityList(ctx, core.CreateSecurityListRequest{
		CreateSecurityListDetails: core.CreateSecurityListDetails{
			CompartmentId: n.compartment, VcnId: vcn.Id, DisplayName: common.String("web"),
			IngressSecurityRules: []core.IngressSecurityRule{{
				Protocol: common.String("6"), Source: common.String("0.0.0.0/0"),
				TcpOptions: &core.TcpOptions{DestinationPortRange: https},
			}},
			EgressSecurityRules: []core.EgressSecurityRule{{
				Protocol: common.String("all"), Destination: common.String("0.0.0.0/0"),
			}},
		},
		RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	assert.Equal(t, core.SecurityListLifecycleStateAvailable, created.LifecycleState)
	assertRecent(t, created.TimeCreated)

	got, err := n.GetSecurityList(ctx, core.GetSecurityListRequest{SecurityListId: created.Id, RequestMetadata: sdkMeta})
	require.NoError(t, err)
	require.Len(t, got.IngressSecurityRules, 1)
	require.Len(t, got.EgressSecurityRules, 1)
	assert.Equal(t, "6", *got.IngressSecurityRules[0].Protocol)
	assert.Equal(t, core.IngressSecurityRuleSourceTypeCidrBlock, got.IngressSecurityRules[0].SourceType)
	require.NotNil(t, got.IngressSecurityRules[0].TcpOptions)
	assert.Equal(t, https, got.IngressSecurityRules[0].TcpOptions.DestinationPortRange)
	assert.Equal(t, "all", *got.EgressSecurityRules[0].Protocol)
	assert.Equal(t, "0.0.0.0/0", *got.EgressSecurityRules[0].Destination)

	updated, err := n.UpdateSecurityList(ctx, core.UpdateSecurityListRequest{
		SecurityListId: created.Id,
		UpdateSecurityListDetails: core.UpdateSecurityListDetails{
			IngressSecurityRules: []core.IngressSecurityRule{},
			EgressSecurityRules:  []core.EgressSecurityRule{},
		},
		RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	assert.NotNil(t, updated.IngressSecurityRules)
	assert.Empty(t, updated.IngressSecurityRules)
	assert.NotNil(t, updated.EgressSecurityRules)
	assert.Empty(t, updated.EgressSecurityRules)

	_, err = n.DeleteSecurityList(ctx, core.DeleteSecurityListRequest{SecurityListId: created.Id, RequestMetadata: sdkMeta})
	require.NoError(t, err)
}

func TestVCNSDKNetworkSecurityGroupRoundTrip(t *testing.T) {
	n := newSDKNet(t)
	ctx := context.Background()
	vcn := n.vcn(t, "10.0.0.0/16")

	nsg, err := n.CreateNetworkSecurityGroup(ctx, core.CreateNetworkSecurityGroupRequest{
		CreateNetworkSecurityGroupDetails: core.CreateNetworkSecurityGroupDetails{
			CompartmentId: n.compartment, VcnId: vcn.Id, DisplayName: common.String("app"),
		},
		RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	assert.Equal(t, "app", *nsg.DisplayName)
	assert.Equal(t, core.NetworkSecurityGroupLifecycleStateAvailable, nsg.LifecycleState)
	assertRecent(t, nsg.TimeCreated)

	list := func() []core.SecurityRule {
		listed, err := n.ListNetworkSecurityGroupSecurityRules(ctx, core.ListNetworkSecurityGroupSecurityRulesRequest{
			NetworkSecurityGroupId: nsg.Id, RequestMetadata: sdkMeta,
		})
		require.NoError(t, err)
		require.NotNil(t, listed.Items)

		return listed.Items
	}

	assert.Empty(t, list())

	added, err := n.AddNetworkSecurityGroupSecurityRules(ctx, core.AddNetworkSecurityGroupSecurityRulesRequest{
		NetworkSecurityGroupId: nsg.Id,
		AddNetworkSecurityGroupSecurityRulesDetails: core.AddNetworkSecurityGroupSecurityRulesDetails{
			SecurityRules: []core.AddSecurityRuleDetails{{
				Direction: core.AddSecurityRuleDetailsDirectionIngress, Protocol: common.String("17"),
				Source: common.String("10.0.0.0/16"), SourceType: core.AddSecurityRuleDetailsSourceTypeCidrBlock,
				UdpOptions: &core.UdpOptions{DestinationPortRange: &core.PortRange{Min: common.Int(53), Max: common.Int(53)}},
			}},
		},
		RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	require.Len(t, added.SecurityRules, 1)
	require.NotNil(t, added.SecurityRules[0].Id)

	rules := list()
	require.Len(t, rules, 1)
	assert.Equal(t, *added.SecurityRules[0].Id, *rules[0].Id)
	assert.Equal(t, core.SecurityRuleDirectionIngress, rules[0].Direction)
	assert.Equal(t, core.SecurityRuleSourceTypeCidrBlock, rules[0].SourceType)
	require.NotNil(t, rules[0].UdpOptions)
	assert.Equal(t, 53, *rules[0].UdpOptions.DestinationPortRange.Min)

	updated, err := n.UpdateNetworkSecurityGroupSecurityRules(ctx, core.UpdateNetworkSecurityGroupSecurityRulesRequest{
		NetworkSecurityGroupId: nsg.Id,
		UpdateNetworkSecurityGroupSecurityRulesDetails: core.UpdateNetworkSecurityGroupSecurityRulesDetails{
			SecurityRules: []core.UpdateSecurityRuleDetails{{
				Id: rules[0].Id, Direction: core.UpdateSecurityRuleDetailsDirectionEgress,
				Protocol: common.String("all"), Destination: common.String("0.0.0.0/0"),
			}},
		},
		RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	require.Len(t, updated.SecurityRules, 1)
	assert.Equal(t, core.SecurityRuleDirectionEgress, updated.SecurityRules[0].Direction)

	_, err = n.RemoveNetworkSecurityGroupSecurityRules(ctx, core.RemoveNetworkSecurityGroupSecurityRulesRequest{
		NetworkSecurityGroupId: nsg.Id,
		RemoveNetworkSecurityGroupSecurityRulesDetails: core.RemoveNetworkSecurityGroupSecurityRulesDetails{
			SecurityRuleIds: []string{*updated.SecurityRules[0].Id},
		},
		RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	assert.Empty(t, list())

	_, err = n.DeleteNetworkSecurityGroup(ctx, core.DeleteNetworkSecurityGroupRequest{
		NetworkSecurityGroupId: nsg.Id, RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
}

// A rule an older version stored without a source is updated and removed by its
// id like any other.
func TestVCNSDKRestoredRuleWithoutASource(t *testing.T) {
	ctx := t.Context()
	src := ociprovider.New()

	vcn, err := src.VCN.CreateVPC(ctx, netdriver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	require.NoError(t, err)

	nsg, err := src.VCN.CreateSecurityGroup(ctx, netdriver.SecurityGroupConfig{Name: "app", VPCID: vcn.ID})
	require.NoError(t, err)

	for _, port := range []int{22, 80} {
		require.NoError(t, src.VCN.AddIngressRule(ctx, nsg.ID, netdriver.SecurityRule{Protocol: "tcp", FromPort: port, ToPort: port}))
	}

	older, err := snapshottest.Take(ctx, src.VCN.Mock, snapshot.Options{})
	require.NoError(t, err)

	older.State = bytes.ReplaceAll(older.State, []byte(`"CIDR":"0.0.0.0/0"`), []byte(`"CIDR":""`))

	p := ociprovider.New()
	require.NoError(t, p.VCN.Restore(ctx, older))

	srv := httptest.NewServer(ociserver.New(ociserver.DriversFrom(p)))
	t.Cleanup(srv.Close)

	network, err := core.NewVirtualNetworkClientWithConfigurationProvider(sdkConfig(t))
	require.NoError(t, err)

	network.Host = srv.URL

	list := func() []core.SecurityRule {
		listed, err := network.ListNetworkSecurityGroupSecurityRules(ctx, core.ListNetworkSecurityGroupSecurityRulesRequest{
			NetworkSecurityGroupId: &nsg.ID, RequestMetadata: sdkMeta,
		})
		require.NoError(t, err)

		return listed.Items
	}

	rules := list()
	require.Len(t, rules, 2)

	updated, err := network.UpdateNetworkSecurityGroupSecurityRules(ctx, core.UpdateNetworkSecurityGroupSecurityRulesRequest{
		NetworkSecurityGroupId: &nsg.ID,
		UpdateNetworkSecurityGroupSecurityRulesDetails: core.UpdateNetworkSecurityGroupSecurityRulesDetails{
			SecurityRules: []core.UpdateSecurityRuleDetails{{
				Id: rules[0].Id, Direction: core.UpdateSecurityRuleDetailsDirectionIngress,
				Protocol: common.String("6"), Source: common.String("10.0.0.0/8"),
			}},
		},
		RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	require.Len(t, updated.SecurityRules, 1)
	assert.Equal(t, "10.0.0.0/8", *updated.SecurityRules[0].Source)

	_, err = network.RemoveNetworkSecurityGroupSecurityRules(ctx, core.RemoveNetworkSecurityGroupSecurityRulesRequest{
		NetworkSecurityGroupId: &nsg.ID,
		RemoveNetworkSecurityGroupSecurityRulesDetails: core.RemoveNetworkSecurityGroupSecurityRulesDetails{
			SecurityRuleIds: []string{*rules[1].Id, *updated.SecurityRules[0].Id},
		},
		RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	assert.Empty(t, list())
}

func TestVCNSDKDHCPOptionsRoundTrip(t *testing.T) {
	n := newSDKNet(t)
	ctx := context.Background()
	vcn := n.vcn(t, "10.0.0.0/16")

	created, err := n.CreateDhcpOptions(ctx, core.CreateDhcpOptionsRequest{
		CreateDhcpDetails: core.CreateDhcpDetails{
			CompartmentId: n.compartment, VcnId: vcn.Id, DisplayName: common.String("dns"),
			Options: []core.DhcpOption{
				core.DhcpDnsOption{
					ServerType: core.DhcpDnsOptionServerTypeCustomdnsserver, CustomDnsServers: []string{"10.0.0.53"},
				},
				core.DhcpSearchDomainOption{SearchDomainNames: []string{"corp.example.com"}},
			},
		},
		RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	assert.Equal(t, core.DhcpOptionsLifecycleStateAvailable, created.LifecycleState)
	assertRecent(t, created.TimeCreated)

	got, err := n.GetDhcpOptions(ctx, core.GetDhcpOptionsRequest{DhcpId: created.Id, RequestMetadata: sdkMeta})
	require.NoError(t, err)
	assert.Equal(t, "dns", *got.DisplayName)
	require.Len(t, got.Options, 2)

	// The SDK picks the concrete type from the option's "type" field.
	dns, ok := got.Options[0].(core.DhcpDnsOption)
	require.True(t, ok, "got %T", got.Options[0])
	assert.Equal(t, core.DhcpDnsOptionServerTypeCustomdnsserver, dns.ServerType)
	assert.Equal(t, []string{"10.0.0.53"}, dns.CustomDnsServers)

	search, ok := got.Options[1].(core.DhcpSearchDomainOption)
	require.True(t, ok, "got %T", got.Options[1])
	assert.Equal(t, []string{"corp.example.com"}, search.SearchDomainNames)

	updated, err := n.UpdateDhcpOptions(ctx, core.UpdateDhcpOptionsRequest{
		DhcpId: created.Id, UpdateDhcpDetails: core.UpdateDhcpDetails{DisplayName: common.String("renamed")},
		RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	assert.Equal(t, "renamed", *updated.DisplayName)

	_, err = n.DeleteDhcpOptions(ctx, core.DeleteDhcpOptionsRequest{DhcpId: created.Id, RequestMetadata: sdkMeta})
	require.NoError(t, err)
}

func TestVCNSDKLocalPeeringRoundTrip(t *testing.T) {
	n := newSDKNet(t)
	ctx := context.Background()

	create := func(cidr string) core.LocalPeeringGateway {
		created, err := n.CreateLocalPeeringGateway(ctx, core.CreateLocalPeeringGatewayRequest{
			CreateLocalPeeringGatewayDetails: core.CreateLocalPeeringGatewayDetails{
				CompartmentId: n.compartment, VcnId: n.vcn(t, cidr).Id,
			},
			RequestMetadata: sdkMeta,
		})
		require.NoError(t, err)
		assert.Equal(t, core.LocalPeeringGatewayPeeringStatusNew, created.PeeringStatus)
		assert.Equal(t, core.LocalPeeringGatewayLifecycleStateAvailable, created.LifecycleState)
		assertRecent(t, created.TimeCreated)

		return created.LocalPeeringGateway
	}

	near, far := create("10.0.0.0/16"), create("172.16.0.0/16")

	_, err := n.ConnectLocalPeeringGateways(ctx, core.ConnectLocalPeeringGatewaysRequest{
		LocalPeeringGatewayId:              near.Id,
		ConnectLocalPeeringGatewaysDetails: core.ConnectLocalPeeringGatewaysDetails{PeerId: far.Id},
		RequestMetadata:                    sdkMeta,
	})
	require.NoError(t, err)

	got, err := n.GetLocalPeeringGateway(ctx, core.GetLocalPeeringGatewayRequest{
		LocalPeeringGatewayId: near.Id, RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	assert.Equal(t, core.LocalPeeringGatewayPeeringStatusPeered, got.PeeringStatus)
	assert.Equal(t, *far.Id, *got.PeerId)
	assert.Equal(t, "172.16.0.0/16", *got.PeerAdvertisedCidr)

	_, err = n.DeleteLocalPeeringGateway(ctx, core.DeleteLocalPeeringGatewayRequest{
		LocalPeeringGatewayId: near.Id, RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
}

// launchVNIC launches an instance in the subnet and returns its primary VNIC.
func (n sdkNet) launchVNIC(t *testing.T, subnetID *string) *string {
	t.Helper()

	ctx := context.Background()

	compute, err := core.NewComputeClientWithConfigurationProvider(sdkConfig(t))
	require.NoError(t, err)

	compute.Host = n.host

	images, err := compute.ListImages(ctx, core.ListImagesRequest{CompartmentId: n.compartment, RequestMetadata: sdkMeta})
	require.NoError(t, err)
	require.NotEmpty(t, images.Items)

	launched, err := compute.LaunchInstance(ctx, core.LaunchInstanceRequest{
		LaunchInstanceDetails: core.LaunchInstanceDetails{
			CompartmentId: n.compartment, AvailabilityDomain: common.String("cloudemu:US-ASHBURN-1-AD-1"),
			Shape:             common.String("VM.Standard2.1"),
			SourceDetails:     core.InstanceSourceViaImageDetails{ImageId: images.Items[0].Id},
			CreateVnicDetails: &core.CreateVnicDetails{SubnetId: subnetID},
		},
		RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)

	attached, err := compute.ListVnicAttachments(ctx, core.ListVnicAttachmentsRequest{
		CompartmentId: n.compartment, InstanceId: launched.Id, RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	require.Len(t, attached.Items, 1)

	return attached.Items[0].VnicId
}

func TestVCNSDKAddressesRoundTrip(t *testing.T) {
	n := newSDKNet(t)
	ctx := context.Background()
	vcn := n.vcn(t, "10.0.0.0/16")
	vnicID := n.launchVNIC(t, n.subnet(t, vcn.Id, "10.0.1.0/24").Id)

	nsg, err := n.CreateNetworkSecurityGroup(ctx, core.CreateNetworkSecurityGroupRequest{
		CreateNetworkSecurityGroupDetails: core.CreateNetworkSecurityGroupDetails{CompartmentId: n.compartment, VcnId: vcn.Id},
		RequestMetadata:                   sdkMeta,
	})
	require.NoError(t, err)

	_, err = n.UpdateVnic(ctx, core.UpdateVnicRequest{
		VnicId:            vnicID,
		UpdateVnicDetails: core.UpdateVnicDetails{DisplayName: common.String("primary"), NsgIds: []string{*nsg.Id}},
		RequestMetadata:   sdkMeta,
	})
	require.NoError(t, err)

	vnic, err := n.GetVnic(ctx, core.GetVnicRequest{VnicId: vnicID, RequestMetadata: sdkMeta})
	require.NoError(t, err)
	assert.Equal(t, "primary", *vnic.DisplayName)
	assert.True(t, *vnic.IsPrimary)
	assert.Equal(t, []string{*nsg.Id}, vnic.NsgIds)
	assert.Equal(t, core.VnicLifecycleStateAvailable, vnic.LifecycleState)
	assertRecent(t, vnic.TimeCreated)

	members, err := n.ListNetworkSecurityGroupVnics(ctx, core.ListNetworkSecurityGroupVnicsRequest{
		NetworkSecurityGroupId: nsg.Id, RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	require.Len(t, members.Items, 1)
	require.NotNil(t, members.Items[0].VnicId)
	assert.Equal(t, *vnicID, *members.Items[0].VnicId)

	private, err := n.CreatePrivateIp(ctx, core.CreatePrivateIpRequest{
		CreatePrivateIpDetails: core.CreatePrivateIpDetails{
			VnicId: vnicID, IpAddress: common.String("10.0.1.50"), DisplayName: common.String("floating"),
		},
		RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	assert.Equal(t, "10.0.1.50", *private.IpAddress)
	assert.False(t, *private.IsPrimary)
	assertRecent(t, private.TimeCreated)

	privates, err := n.ListPrivateIps(ctx, core.ListPrivateIpsRequest{VnicId: vnicID, RequestMetadata: sdkMeta})
	require.NoError(t, err)
	assert.Len(t, privates.Items, 2, "the primary address and the new one")

	public, err := n.CreatePublicIp(ctx, core.CreatePublicIpRequest{
		CreatePublicIpDetails: core.CreatePublicIpDetails{
			CompartmentId: n.compartment, Lifetime: core.CreatePublicIpDetailsLifetimeReserved, PrivateIpId: private.Id,
		},
		RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	assert.NotEmpty(t, *public.IpAddress)
	assert.Equal(t, core.PublicIpLifetimeReserved, public.Lifetime)
	assert.Equal(t, core.PublicIpScopeRegion, public.Scope)
	assert.Equal(t, *private.Id, *public.AssignedEntityId)
	assertRecent(t, public.TimeCreated)

	freed, err := n.UpdatePublicIp(ctx, core.UpdatePublicIpRequest{
		PublicIpId: public.Id, UpdatePublicIpDetails: core.UpdatePublicIpDetails{PrivateIpId: common.String("")},
		RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	assert.Nil(t, freed.AssignedEntityId)

	_, err = n.DeletePublicIp(ctx, core.DeletePublicIpRequest{PublicIpId: public.Id, RequestMetadata: sdkMeta})
	require.NoError(t, err)

	_, err = n.DeletePrivateIp(ctx, core.DeletePrivateIpRequest{PrivateIpId: private.Id, RequestMetadata: sdkMeta})
	require.NoError(t, err)

	_, err = n.GetPrivateIp(ctx, core.GetPrivateIpRequest{PrivateIpId: private.Id, RequestMetadata: sdkMeta})
	assertSDKNotFound(t, err)
}

// An empty list must decode to an empty slice: the SDK leaves Items nil when
// the body is null.
func TestVCNSDKEmptyLists(t *testing.T) {
	n := newSDKNet(t)
	ctx := context.Background()
	home := n.compartment

	for name, list := range map[string]func() (any, error){
		"vcns": func() (any, error) {
			r, err := n.ListVcns(ctx, core.ListVcnsRequest{CompartmentId: home, RequestMetadata: sdkMeta})
			return r.Items, err
		},
		"subnets": func() (any, error) {
			r, err := n.ListSubnets(ctx, core.ListSubnetsRequest{CompartmentId: home, RequestMetadata: sdkMeta})
			return r.Items, err
		},
		"routeTables": func() (any, error) {
			r, err := n.ListRouteTables(ctx, core.ListRouteTablesRequest{CompartmentId: home, RequestMetadata: sdkMeta})
			return r.Items, err
		},
		"securityLists": func() (any, error) {
			r, err := n.ListSecurityLists(ctx, core.ListSecurityListsRequest{CompartmentId: home, RequestMetadata: sdkMeta})
			return r.Items, err
		},
		"networkSecurityGroups": func() (any, error) {
			r, err := n.ListNetworkSecurityGroups(ctx,
				core.ListNetworkSecurityGroupsRequest{CompartmentId: home, RequestMetadata: sdkMeta})
			return r.Items, err
		},
		"internetGateways": func() (any, error) {
			r, err := n.ListInternetGateways(ctx, core.ListInternetGatewaysRequest{CompartmentId: home, RequestMetadata: sdkMeta})
			return r.Items, err
		},
		"natGateways": func() (any, error) {
			r, err := n.ListNatGateways(ctx, core.ListNatGatewaysRequest{CompartmentId: home, RequestMetadata: sdkMeta})
			return r.Items, err
		},
		"serviceGateways": func() (any, error) {
			r, err := n.ListServiceGateways(ctx, core.ListServiceGatewaysRequest{CompartmentId: home, RequestMetadata: sdkMeta})
			return r.Items, err
		},
		"dhcpOptions": func() (any, error) {
			r, err := n.ListDhcpOptions(ctx, core.ListDhcpOptionsRequest{CompartmentId: home, RequestMetadata: sdkMeta})
			return r.Items, err
		},
		"localPeeringGateways": func() (any, error) {
			r, err := n.ListLocalPeeringGateways(ctx,
				core.ListLocalPeeringGatewaysRequest{CompartmentId: home, RequestMetadata: sdkMeta})
			return r.Items, err
		},
		"publicIps": func() (any, error) {
			r, err := n.ListPublicIps(ctx, core.ListPublicIpsRequest{
				CompartmentId: home, Scope: core.ListPublicIpsScopeRegion, RequestMetadata: sdkMeta,
			})
			return r.Items, err
		},
	} {
		t.Run(name, func(t *testing.T) {
			items, err := list()
			require.NoError(t, err)
			assert.NotNil(t, items, "the wire body must be [], not null")
			assert.Empty(t, items)
		})
	}
}

func TestVCNSDKPagination(t *testing.T) {
	n := newSDKNet(t)
	ctx := context.Background()
	vcn := n.vcn(t, "10.0.0.0/16")

	want := make([]string, 0, 5)
	for _, cidr := range []string{"10.0.1.0/24", "10.0.2.0/24", "10.0.3.0/24", "10.0.4.0/24", "10.0.5.0/24"} {
		want = append(want, *n.subnet(t, vcn.Id, cidr).Id)
	}

	got := collectPages(t, 2, func(page *string) ([]string, *string, error) {
		listed, err := n.ListSubnets(ctx, core.ListSubnetsRequest{
			CompartmentId: n.compartment, VcnId: vcn.Id, Limit: common.Int(2), Page: page, RequestMetadata: sdkMeta,
		})

		ids := make([]string, 0, len(listed.Items))
		for i := range listed.Items {
			ids = append(ids, *listed.Items[i].Id)
		}

		return ids, listed.OpcNextPage, err
	})
	assert.ElementsMatch(t, want, got)
}

func TestVCNSDKNotFound(t *testing.T) {
	n := newSDKNet(t)
	ctx := context.Background()
	missing := common.String(missingOCID)

	for name, get := range map[string]func() error{
		"vcn": func() error {
			_, err := n.GetVcn(ctx, core.GetVcnRequest{VcnId: missing, RequestMetadata: sdkMeta})
			return err
		},
		"subnet": func() error {
			_, err := n.GetSubnet(ctx, core.GetSubnetRequest{SubnetId: missing, RequestMetadata: sdkMeta})
			return err
		},
		"routeTable": func() error {
			_, err := n.GetRouteTable(ctx, core.GetRouteTableRequest{RtId: missing, RequestMetadata: sdkMeta})
			return err
		},
		"securityList": func() error {
			_, err := n.GetSecurityList(ctx, core.GetSecurityListRequest{SecurityListId: missing, RequestMetadata: sdkMeta})
			return err
		},
		"networkSecurityGroup": func() error {
			_, err := n.GetNetworkSecurityGroup(ctx,
				core.GetNetworkSecurityGroupRequest{NetworkSecurityGroupId: missing, RequestMetadata: sdkMeta})
			return err
		},
		"internetGateway": func() error {
			_, err := n.GetInternetGateway(ctx, core.GetInternetGatewayRequest{IgId: missing, RequestMetadata: sdkMeta})
			return err
		},
		"natGateway": func() error {
			_, err := n.GetNatGateway(ctx, core.GetNatGatewayRequest{NatGatewayId: missing, RequestMetadata: sdkMeta})
			return err
		},
		"serviceGateway": func() error {
			_, err := n.GetServiceGateway(ctx, core.GetServiceGatewayRequest{ServiceGatewayId: missing, RequestMetadata: sdkMeta})
			return err
		},
		"dhcpOptions": func() error {
			_, err := n.GetDhcpOptions(ctx, core.GetDhcpOptionsRequest{DhcpId: missing, RequestMetadata: sdkMeta})
			return err
		},
		"localPeeringGateway": func() error {
			_, err := n.GetLocalPeeringGateway(ctx,
				core.GetLocalPeeringGatewayRequest{LocalPeeringGatewayId: missing, RequestMetadata: sdkMeta})
			return err
		},
		"vnic": func() error {
			_, err := n.GetVnic(ctx, core.GetVnicRequest{VnicId: missing, RequestMetadata: sdkMeta})
			return err
		},
		"privateIp": func() error {
			_, err := n.GetPrivateIp(ctx, core.GetPrivateIpRequest{PrivateIpId: missing, RequestMetadata: sdkMeta})
			return err
		},
		"publicIp": func() error {
			_, err := n.GetPublicIp(ctx, core.GetPublicIpRequest{PublicIpId: missing, RequestMetadata: sdkMeta})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) { assertSDKNotFound(t, get()) })
	}
}
