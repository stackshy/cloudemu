package vcn_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func errOf[T any](_ T, err error) error { return err }

// The library refuses what the API refuses, with the same message.
func TestInvalidInput(t *testing.T) {
	m := newMock(t)
	ctx := t.Context()
	// The server stamps the compartment of a request that names none like this.
	unnamed := scope.WithNamedCompartment(ctx, "")
	v := newVCN(t, m, vcnCIDR)
	badLabel := map[string]string{driver.OCITagDNSLabel: "1st"}

	const (
		noCompartment = "compartmentId is required"
		badDNSLabel   = "dnsLabel must start with a letter, contain only letters and digits, and be at most 15 characters"
	)

	for _, tt := range []struct {
		name string
		err  error
		want string
	}{
		{"VCN without a compartment", errOf(m.CreateVCN(ctx, driver.OCIVCNSpec{CIDRBlock: vcnCIDR})), noCompartment},
		{"VCN with a bad label", errOf(m.CreateVCN(ctx, driver.OCIVCNSpec{CompartmentID: "c", Tags: badLabel})), badDNSLabel},
		{"VCN with both CIDR fields", errOf(m.CreateVCN(ctx, driver.OCIVCNSpec{
			CompartmentID: "c", CIDRBlock: vcnCIDR, CIDRBlocks: []string{vcnCIDR},
		})), "cidrBlock and cidrBlocks are mutually exclusive"},
		{"VCNs in an unknown state", errOf(m.FindVCNs(ctx, driver.OCIVCNFilter{State: "BUSY"})),
			"lifecycleState BUSY is not one of PROVISIONING, AVAILABLE, TERMINATING, TERMINATED"},
		{"no CIDR to add", m.AddVCNCIDR(ctx, v.ID, ""), "cidrBlock is required"},
		{"no CIDR to remove", m.RemoveVCNCIDR(ctx, v.ID, ""), "cidrBlock is required"},
		{"subnet without a compartment", errOf(m.CreateSubnet(unnamed, driver.SubnetConfig{VPCID: v.ID, CIDRBlock: subnetCIDR})), noCompartment},
		{"subnet with a bad label", errOf(m.CreateSubnet(ctx, driver.SubnetConfig{VPCID: v.ID, CIDRBlock: subnetCIDR, Tags: badLabel})),
			badDNSLabel},
		{"internet gateway without a compartment", errOf(m.CreateInternetGateway(unnamed, driver.InternetGatewayConfig{})), noCompartment},
		{"NAT gateway without a compartment", errOf(m.CreateNATGateway(unnamed, driver.NATGatewayConfig{SubnetID: v.ID})), noCompartment},
		{"DHCP options without a compartment", errOf(m.CreateDHCPOptions(unnamed, v.ID, "d", "", nil, nil)), noCompartment},
		{"peering gateway without a compartment", errOf(m.CreateLocalPeeringGateway(unnamed, v.ID, nil)), noCompartment},
		{"NSG without a compartment", errOf(m.CreateSecurityGroup(unnamed, driver.SecurityGroupConfig{VPCID: v.ID})), noCompartment},
		{"route table without a compartment", errOf(m.CreateRouteTable(unnamed, driver.RouteTableConfig{VPCID: v.ID})), noCompartment},
		{"security list without a compartment", errOf(m.CreateNetworkACL(unnamed, v.ID, nil)), noCompartment},
		{"move to nowhere", m.ChangeCompartment(ctx, v.ID, ""), noCompartment},
		{"peering with nothing", m.ConnectLocalPeeringGateways(ctx, "g", ""), "peerId is required"},
		{"service gateway without a compartment", errOf(m.CreateServiceGateway(ctx, driver.OCIServiceGatewaySpec{VCNID: v.ID})), noCompartment},
		{"service gateway without a service", errOf(m.CreateServiceGateway(ctx, driver.OCIServiceGatewaySpec{CompartmentID: "c", VCNID: v.ID})),
			"at least one service is required"},
		{"public IP without a compartment", errOf(m.CreatePublicIP(ctx, driver.OCIPublicIPSpec{})), noCompartment},
		{"ephemeral public IP on nothing", errOf(m.CreatePublicIP(ctx, driver.OCIPublicIPSpec{
			CompartmentID: "c", Lifetime: driver.OCILifetimeEphemeral,
		})), "privateIpId is required for an ephemeral public IP"},
		{"private IP without a VNIC", errOf(m.CreatePrivateIP(ctx, "", "", "", "")), "vnicId is required"},
		{"private IPs of nothing", errOf(m.FindPrivateIPs(ctx, driver.OCIPrivateIPFilter{})), "vnicId or subnetId is required"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(tt.err))
			assert.Equal(t, tt.want, cerrors.Message(tt.err))
		})
	}
}

func TestGetUnknown(t *testing.T) {
	m := newMock(t)
	ctx := t.Context()

	for _, tt := range []struct {
		err  error
		want string
	}{
		{errOf(m.GetVCN(ctx, "x")), "vcn x not found"},
		{errOf(m.GetVCNSubnet(ctx, "x")), "subnet x not found"},
		{errOf(m.GetVCNRouteTable(ctx, "x")), "routeTable x not found"},
		{errOf(m.GetSecurityList(ctx, "x")), "securityList x not found"},
		{errOf(m.GetNSG(ctx, "x")), "networkSecurityGroup x not found"},
		{errOf(m.GetInternetGateway(ctx, "x")), "internetGateway x not found"},
		{errOf(m.GetNATGateway(ctx, "x")), "natGateway x not found"},
		{errOf(m.GetServiceGateway(ctx, "x")), "serviceGateway x not found"},
		{errOf(m.GetLocalPeeringGateway(ctx, "x")), "localPeeringGateway x not found"},
		{errOf(m.GetDHCPOptions(ctx, "x")), "dhcpOptions x not found"},
		{errOf(m.GetPublicIP(ctx, "x")), "publicIp x not found"},
		{errOf(m.GetPrivateIP(ctx, "x")), "privateIp x not found"},
		{errOf(m.GetVNIC(ctx, "x")), "vnic x not found"},
		{m.AssignPublicIP(ctx, "x", ""), "publicIp x not found"},
		{m.DeletePublicIP(ctx, "x"), "publicIp x not found"},
		{errOf(m.UpdateNSGRules(ctx, "x", nil)), "networkSecurityGroup x not found"},
	} {
		assert.Equal(t, cerrors.NotFound, cerrors.GetCode(tt.err), tt.want)
		assert.Equal(t, tt.want, cerrors.Message(tt.err))
	}
}

// A refused CIDR block leaves no VCN behind.
func TestCreateVCNTakesAllBlocksOrNone(t *testing.T) {
	m := newMock(t)
	ctx := t.Context()

	_, err := m.CreateVCN(ctx, driver.OCIVCNSpec{CompartmentID: testCompartment, CIDRBlocks: []string{vcnCIDR, subnetCIDR}})
	assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err))

	left, err := m.FindVCNs(ctx, driver.OCIVCNFilter{})
	require.NoError(t, err)
	assert.Empty(t, left)

	v, err := m.CreateVCN(ctx, driver.OCIVCNSpec{CompartmentID: otherCompartment, CIDRBlocks: []string{vcnCIDR, "10.1.0.0/16"}})
	require.NoError(t, err)
	assert.Equal(t, []string{vcnCIDR, "10.1.0.0/16"}, m.VCNCIDRs(v.ID))
	assert.Equal(t, otherCompartment, m.Scope(v.ID).Compartment)

	found, err := m.FindVCNs(ctx, driver.OCIVCNFilter{State: "available"})
	require.NoError(t, err)
	assert.Len(t, found, 1)
}

func TestAssignPublicIP(t *testing.T) {
	m := newMock(t)
	ctx := t.Context()
	v := newVCN(t, m, vcnCIDR)

	privateIP := func(cidr string, tags map[string]string) string {
		s, err := m.CreateSubnet(ctx, driver.SubnetConfig{VPCID: v.ID, CIDRBlock: cidr, Tags: tags})
		require.NoError(t, err)

		nic, err := m.CreateNetworkInterface(ctx, s.ID, "", nil, nil)
		require.NoError(t, err)

		ips, err := m.FindPrivateIPs(ctx, driver.OCIPrivateIPFilter{VNICID: nic.ID})
		require.NoError(t, err)
		require.Len(t, ips, 1)

		return ips[0].ID
	}

	open := privateIP(subnetCIDR, nil)
	closed := privateIP("10.0.2.0/24", map[string]string{driver.OCITagProhibitPublicIP: "true"})

	reserved, err := m.CreatePublicIP(ctx, driver.OCIPublicIPSpec{CompartmentID: testCompartment, PrivateIPID: open})
	require.NoError(t, err)
	assert.Equal(t, open, reserved.AssociationID)
	assert.Equal(t, driver.OCILifetimeReserved, reserved.AllocationMethod)

	err = m.AssignPublicIP(ctx, reserved.AllocationID, closed)
	assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err))
	assert.Contains(t, cerrors.Message(err), "prohibits public IPs on its VNICs")

	held, err := m.GetPublicIP(ctx, reserved.AllocationID)
	require.NoError(t, err)
	assert.Equal(t, open, held.AssociationID, "a refused move keeps the assignment")

	require.NoError(t, m.DeletePublicIP(ctx, reserved.AllocationID))

	ephemeral, err := m.CreatePublicIP(ctx, driver.OCIPublicIPSpec{
		CompartmentID: testCompartment, Lifetime: driver.OCILifetimeEphemeral, PrivateIPID: open,
	})
	require.NoError(t, err)

	err = m.AssignPublicIP(ctx, ephemeral.AllocationID, "")
	assert.Equal(t, "ephemeral public IP "+ephemeral.AllocationID+" cannot be reassigned or unassigned; delete it instead",
		cerrors.Message(err))
}

func TestNSGRules(t *testing.T) {
	m := newMock(t)
	ctx := t.Context()
	v := newVCN(t, m, vcnCIDR)

	nsg, err := m.CreateSecurityGroup(ctx, driver.SecurityGroupConfig{VPCID: v.ID})
	require.NoError(t, err)

	added, err := m.AddNSGRules(ctx, nsg.ID, []driver.OCINSGRule{
		{Rule: driver.SecurityRule{Protocol: "tcp", FromPort: 22, ToPort: 22}},
	})
	require.NoError(t, err)
	require.Len(t, added, 1)
	assert.Equal(t, "0.0.0.0/0", added[0].Rule.CIDR, "a rule without a source covers every address")

	_, err = m.UpdateNSGRules(ctx, nsg.ID, []driver.OCINSGRule{{ID: "x", Egress: true}})
	assert.Equal(t, `security rule "x" not found`, cerrors.Message(err))

	updated, err := m.UpdateNSGRules(ctx, nsg.ID, []driver.OCINSGRule{{ID: added[0].ID, Egress: true,
		Rule: driver.SecurityRule{Protocol: "-1"}}})
	require.NoError(t, err)

	err = m.RemoveNSGRules(ctx, nsg.ID, []string{added[0].ID})
	assert.Equal(t, cerrors.NotFound, cerrors.GetCode(err))
	assert.Equal(t, "security rule "+added[0].ID+" not found in "+nsg.ID, cerrors.Message(err))
	require.NoError(t, m.RemoveNSGRules(ctx, nsg.ID, []string{updated[0].ID}))

	info, err := m.GetNSG(ctx, nsg.ID)
	require.NoError(t, err)
	assert.Empty(t, info.IngressRules)
	assert.Empty(t, info.EgressRules)
}

func TestSecurityListRuleWithoutSource(t *testing.T) {
	m := newMock(t)
	ctx := t.Context()

	list, err := m.CreateNetworkACL(ctx, newVCN(t, m, vcnCIDR).ID, nil)
	require.NoError(t, err)
	require.NoError(t, m.ReplaceNetworkACLRules(ctx, list.ID, []driver.NetworkACLRule{{RuleNumber: 1, Action: "allow"}}))

	list, err = m.GetSecurityList(ctx, list.ID)
	require.NoError(t, err)
	assert.Equal(t, "0.0.0.0/0", list.Rules[0].CIDR)
}
