package vnet

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/azure/loadbalancer"
	"github.com/stackshy/cloudemu/v2/providers/azure/privatedns"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
	pddriver "github.com/stackshy/cloudemu/v2/services/privatedns/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	linkRG   = "rg-1"
	linkZone = "privatelink.blob.core.windows.net"
	linkBase = "/subscriptions/sub-1/resourceGroups/rg-1/providers/"
)

func netID(path string) string { return linkBase + "Microsoft.Network/" + path }

// failingDNS refuses to write records into one zone.
type failingDNS struct {
	PrivateDNS
	zone string
}

func (f failingDNS) CreateOrUpdateRecordSet(ctx context.Context, rg, zone, recordType, name string,
	rs pddriver.RecordSet,
) (*pddriver.RecordSet, bool, error) {
	if zone == f.zone {
		return nil, false, errors.New("zone is read-only")
	}

	return f.PrivateDNS.CreateOrUpdateRecordSet(ctx, rg, zone, recordType, name, rs)
}

// fixedVMs is a VMPower with a fixed list of virtual machines.
type fixedVMs []computedriver.Instance

func (v fixedVMs) DescribeInstances(context.Context, []string, []computedriver.DescribeFilter,
	...computedriver.DescribeInstancesOptions,
) ([]computedriver.Instance, error) {
	return v, nil
}

// linkedSubnet creates a named VNet and subnet, as the ARM handler stores them,
// and returns the subnet's ARM id.
func linkedSubnet(t *testing.T, m *Mock, name, cidr string, tags map[string]string) string {
	t.Helper()

	ctx := context.Background()

	vn, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16", Tags: map[string]string{
		armVNetNameTag: "vn-" + name, armVNetRGTag: linkRG,
	}})
	require.NoError(t, err)

	all := map[string]string{armSubnetNameTag: name}
	for k, v := range tags {
		all[k] = v
	}

	_, err = m.CreateSubnet(ctx, driver.SubnetConfig{VPCID: vn.ID, CIDRBlock: cidr, Tags: all})
	require.NoError(t, err)

	return netID("virtualNetworks/vn-" + name + "/subnets/" + name)
}

func endpointTo(name, subnetID, account string) driver.AzurePrivateEndpoint {
	return driver.AzurePrivateEndpoint{
		Name: name, ResourceGroup: linkRG, SubnetID: subnetID,
		PrivateLinkServiceConnections: []driver.AzurePrivateLinkServiceConnection{{
			Name: "c", PrivateLinkServiceID: linkBase + "Microsoft.Storage/storageAccounts/" + account,
		}},
	}
}

func groupOn(name string, zones ...string) driver.AzurePrivateDNSZoneGroup {
	g := driver.AzurePrivateDNSZoneGroup{Name: name}
	for _, z := range zones {
		g.Configs = append(g.Configs, driver.AzurePrivateDNSZoneConfig{Name: z, PrivateDNSZoneID: netID("privateDnsZones/" + z)})
	}

	return g
}

// newDNSMock is a Mock wired to a private DNS store holding zones.
func newDNSMock(t *testing.T, zones ...string) (*Mock, *privatedns.Mock) {
	t.Helper()

	dns := privatedns.New(config.NewOptions())
	for _, z := range zones {
		_, _, err := dns.CreateOrUpdatePrivateZone(context.Background(), linkRG, z, pddriver.PrivateZone{Location: "global"})
		require.NoError(t, err)
	}

	m := newTestMock()
	m.SetPrivateDNS(dns)

	return m, dns
}

// aRecord is the address of record name in zone, or "" when there is none.
func aRecord(t *testing.T, dns *privatedns.Mock, zone, name string) string {
	t.Helper()

	rs, err := dns.GetRecordSet(context.Background(), linkRG, zone, "A", name)
	if cerrors.IsNotFound(err) {
		return ""
	}

	require.NoError(t, err)
	assert.Equal(t, int64(10), *rs.TTL)

	return rs.RecordData["aRecords"].([]any)[0].(map[string]any)["ipv4Address"].(string)
}

// The record of a private endpoint follows its zone group and the endpoint
// through create, update and delete.
func TestPrivateEndpointRecordLifecycle(t *testing.T) {
	ctx := context.Background()
	m, dns := newDNSMock(t, linkZone, "z2")
	first := linkedSubnet(t, m, "s1", "10.0.1.0/24", nil)
	second := linkedSubnet(t, m, "s2", "10.0.2.0/24", nil)

	m.PutAzurePrivateEndpoint(ctx, endpointTo("pe", first, "StOne"))

	stored, created, err := m.PutAzurePrivateDNSZoneGroup(ctx, linkRG, "pe", groupOn("default", linkZone))
	require.NoError(t, err)
	assert.True(t, created)
	assert.Equal(t, "10.0.1.4", aRecord(t, dns, linkZone, "stone"))

	wantSets := []driver.AzurePrivateDNSRecordSet{{
		RecordType: "A", Name: "stone", FQDN: "stone." + linkZone, TTL: 10, IPAddresses: []string{"10.0.1.4"},
	}}
	assert.Equal(t, wantSets, stored.Configs[0].RecordSets)

	got, err := m.GetAzurePrivateDNSZoneGroup(ctx, linkRG, "pe", "default")
	require.NoError(t, err)
	assert.Equal(t, stored, got)

	list, err := m.ListAzurePrivateDNSZoneGroups(ctx, linkRG, "pe")
	require.NoError(t, err)
	assert.Equal(t, []driver.AzurePrivateDNSZoneGroup{stored}, list)

	pe, _ := m.GetAzurePrivateEndpoint(ctx, linkRG, "pe")
	assert.Nil(t, pe.DNSZoneGroups[0].Configs[0].RecordSets, "record sets are computed, never stored")

	// Another zone moves the record.
	_, created, err = m.PutAzurePrivateDNSZoneGroup(ctx, linkRG, "pe", groupOn("default", "z2"))
	require.NoError(t, err)
	assert.False(t, created)
	assert.Empty(t, aRecord(t, dns, linkZone, "stone"))
	assert.Equal(t, "10.0.1.4", aRecord(t, dns, "z2", "stone"))

	// Another connection and subnet rename and readdress it.
	m.PutAzurePrivateEndpoint(ctx, endpointTo("pe", second, "sttwo"))
	assert.Empty(t, aRecord(t, dns, "z2", "stone"))
	assert.Equal(t, "10.0.2.4", aRecord(t, dns, "z2", "sttwo"))

	require.NoError(t, m.DeleteAzurePrivateDNSZoneGroup(ctx, linkRG, "pe", "default"))
	assert.Empty(t, aRecord(t, dns, "z2", "sttwo"))
	assert.True(t, cerrors.IsNotFound(m.DeleteAzurePrivateDNSZoneGroup(ctx, linkRG, "pe", "default")))
	assert.True(t, cerrors.IsNotFound(m.DeleteAzurePrivateDNSZoneGroup(ctx, linkRG, "ghost", "default")))

	_, _, err = m.PutAzurePrivateDNSZoneGroup(ctx, linkRG, "pe", groupOn("default", linkZone, "z2"))
	require.NoError(t, err)
	assert.True(t, m.DeleteAzurePrivateEndpoint(ctx, linkRG, "pe"))
	assert.False(t, m.DeleteAzurePrivateEndpoint(ctx, linkRG, "pe"))
	assert.Empty(t, aRecord(t, dns, linkZone, "sttwo"))
	assert.Empty(t, aRecord(t, dns, "z2", "sttwo"))
}

// Two endpoints on one resource share a record: deleting one leaves the
// record to the other.
func TestSharedEndpointRecord(t *testing.T) {
	ctx := context.Background()
	m, dns := newDNSMock(t, linkZone)

	for i, name := range []string{"a", "b"} {
		sub := linkedSubnet(t, m, "s"+name, fmt.Sprintf("10.0.%d.0/24", i+1), nil)
		m.PutAzurePrivateEndpoint(ctx, endpointTo(name, sub, "st"))

		_, _, err := m.PutAzurePrivateDNSZoneGroup(ctx, linkRG, name, groupOn("default", linkZone))
		require.NoError(t, err)
	}

	assert.Equal(t, "10.0.2.4", aRecord(t, dns, linkZone, "st"), "the last writer owns the record")

	m.DeleteAzurePrivateEndpoint(ctx, linkRG, "b")
	assert.Equal(t, "10.0.1.4", aRecord(t, dns, linkZone, "st"))

	m.DeleteAzurePrivateEndpoint(ctx, linkRG, "a")
	assert.Empty(t, aRecord(t, dns, linkZone, "st"))
}

// An endpoint without a subnet has no address: it writes no record and leaves
// a record of that name alone.
func TestEndpointWithoutAddressWritesNoRecord(t *testing.T) {
	ctx := context.Background()
	m, dns := newDNSMock(t, linkZone)
	ttl := int64(10)

	_, _, err := dns.CreateOrUpdateRecordSet(ctx, linkRG, linkZone, "A", "st", pddriver.RecordSet{
		TTL: &ttl, RecordData: map[string]any{"aRecords": []any{map[string]any{"ipv4Address": "192.0.2.1"}}},
	})
	require.NoError(t, err)

	m.PutAzurePrivateEndpoint(ctx, endpointTo("pe", "", "st"))

	g, _, err := m.PutAzurePrivateDNSZoneGroup(ctx, linkRG, "pe", groupOn("default", linkZone))
	require.NoError(t, err)
	assert.Empty(t, g.Configs[0].RecordSets)
	assert.Equal(t, "192.0.2.1", aRecord(t, dns, linkZone, "st"))
}

// A refused or failed zone group write changes neither the group nor the
// records.
func TestZoneGroupFailureLeavesNoHalfWrite(t *testing.T) {
	ctx := context.Background()
	m, dns := newDNSMock(t, linkZone, "z2", "z3")
	m.PutAzurePrivateEndpoint(ctx, endpointTo("pe", linkedSubnet(t, m, "s1", "10.0.1.0/24", nil), "st"))

	_, _, err := m.PutAzurePrivateDNSZoneGroup(ctx, linkRG, "pe", groupOn("default", "z2", "ghost"))
	require.Error(t, err)
	assert.True(t, cerrors.IsInvalidArgument(err))
	assert.Equal(t, driver.AzureCodeInvalidResourceReference, cerrors.ReasonOf(err))
	assert.Contains(t, cerrors.Message(err), netID("privateEndpoints/pe/privateDnsZoneGroups/default"))
	assert.Empty(t, aRecord(t, dns, "z2", "st"))

	_, err = m.GetAzurePrivateDNSZoneGroup(ctx, linkRG, "pe", "default")
	assert.True(t, cerrors.IsNotFound(err))

	want, _, err := m.PutAzurePrivateDNSZoneGroup(ctx, linkRG, "pe", groupOn("default", linkZone))
	require.NoError(t, err)

	m.SetPrivateDNS(failingDNS{PrivateDNS: dns, zone: "z3"})

	_, _, err = m.PutAzurePrivateDNSZoneGroup(ctx, linkRG, "pe", groupOn("default", "z2", "z3"))
	require.ErrorContains(t, err, "zone is read-only")
	assert.Empty(t, aRecord(t, dns, "z2", "st"), "the record already written is taken back")
	assert.Equal(t, "10.0.1.4", aRecord(t, dns, linkZone, "st"), "the old record comes back")

	got, err := m.GetAzurePrivateDNSZoneGroup(ctx, linkRG, "pe", "default")
	require.NoError(t, err)
	assert.Equal(t, want, got)

	_, _, err = m.PutAzurePrivateDNSZoneGroup(ctx, linkRG, "pe", groupOn("new", "z3"))
	require.Error(t, err)

	_, err = m.GetAzurePrivateDNSZoneGroup(ctx, linkRG, "pe", "new")
	assert.True(t, cerrors.IsNotFound(err), "a failed create leaves no group")
}

// However concurrent group and endpoint writes interleave, the record ends up
// matching the stored endpoint.
func TestConcurrentEndpointRecordsSettle(t *testing.T) {
	ctx := context.Background()
	m, dns := newDNSMock(t, linkZone)
	sub := linkedSubnet(t, m, "s1", "10.0.1.0/24", nil)

	const rounds = 50

	for range rounds {
		m.PutAzurePrivateEndpoint(ctx, endpointTo("pe", sub, "st"))

		var wg sync.WaitGroup

		for _, f := range []func(){
			func() { _, _, _ = m.PutAzurePrivateDNSZoneGroup(ctx, linkRG, "pe", groupOn("a", linkZone)) },
			func() { _, _, _ = m.PutAzurePrivateDNSZoneGroup(ctx, linkRG, "pe", groupOn("b", linkZone)) },
			func() { _ = m.DeleteAzurePrivateDNSZoneGroup(ctx, linkRG, "pe", "a") },
			func() { m.DeleteAzurePrivateEndpoint(ctx, linkRG, "pe") },
			func() { m.PutAzurePrivateEndpoint(ctx, endpointTo("pe", sub, "st")) },
		} {
			wg.Go(f)
		}

		wg.Wait()

		want := ""
		if groups, err := m.ListAzurePrivateDNSZoneGroups(ctx, linkRG, "pe"); err == nil && len(groups) > 0 {
			want = "10.0.1.4"
		}

		require.Equal(t, want, aRecord(t, dns, linkZone, "st"))
		m.DeleteAzurePrivateEndpoint(ctx, linkRG, "pe")
		require.Empty(t, aRecord(t, dns, linkZone, "st"))
	}
}

// A NIC joins only pools and inbound NAT rules that exist.
func TestNICLoadBalancerReferences(t *testing.T) {
	ctx := context.Background()
	lbs := loadbalancer.New(config.NewOptions())

	_, err := lbs.CreateOrUpdateAzureLoadBalancer(ctx, linkRG, "lb", lbdriver.AzureLoadBalancer{
		BackendPools: []string{"web"}, NatRules: []lbdriver.AzureLBNatRule{{Name: "rdp"}},
	})
	require.NoError(t, err)

	tests := []struct {
		name       string
		pool, rule string
		wantReason string
		wantErr    bool
	}{
		{name: "both exist", pool: "loadBalancers/LB/backendAddressPools/WEB", rule: "loadBalancers/lb/inboundNatRules/RDP"},
		{name: "missing pool", pool: "loadBalancers/lb/backendAddressPools/x", wantErr: true, wantReason: "InvalidResourceReference"},
		{name: "missing rule", rule: "loadBalancers/lb/inboundNatRules/x", wantErr: true, wantReason: "InvalidResourceReference"},
		{name: "missing balancer", pool: "loadBalancers/x/backendAddressPools/web", wantErr: true, wantReason: "InvalidResourceReference"},
		{name: "rule used as pool", pool: "loadBalancers/lb/inboundNatRules/rdp", wantErr: true},
		{name: "not a balancer", rule: "natGateways/x", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestMock()
			m.SetLoadBalancers(lbs)

			ipc := driver.AzureIPConfig{Name: "ipc"}
			if tc.pool != "" {
				ipc.LBBackendPoolIDs = []string{netID(tc.pool)}
			}

			if tc.rule != "" {
				ipc.LBInboundNatRuleIDs = []string{netID(tc.rule)}
			}

			nic, err := m.CreateOrUpdateNetworkInterface(ctx, linkRG, "nic", driver.AzureNICConfig{IPConfigs: []driver.AzureIPConfig{ipc}})
			if !tc.wantErr {
				require.NoError(t, err)
				assert.Equal(t, ipc.LBInboundNatRuleIDs, nic.IPConfigs[0].LBInboundNatRuleIDs)

				return
			}

			require.Error(t, err)
			assert.True(t, cerrors.IsInvalidArgument(err))
			assert.Equal(t, tc.wantReason, cerrors.ReasonOf(err))

			_, err = m.GetNetworkInterface(ctx, linkRG, "nic")
			assert.True(t, cerrors.IsNotFound(err), "the refused NIC is not stored")
		})
	}
}

// Effective routes need a running VM, and combine the VNet's system routes
// with the subnet's route table.
func TestEffectiveRoutes(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	sub := linkedSubnet(t, m, "s1", "10.0.1.0/24", map[string]string{armSubnetRouteTableTag: netID("routeTables/rt")})
	vnets, err := m.DescribeVPCs(ctx, nil)
	require.NoError(t, err)

	rt, err := m.CreateRouteTable(ctx, driver.RouteTableConfig{VPCID: vnets[0].ID, Tags: map[string]string{
		armRouteTableNameTag: "rt", armRouteTableRGTag: "RG-1",
	}})
	require.NoError(t, err)

	disabled := true
	require.NoError(t, m.PutAzureRouteTableMetadata(ctx, rt.ID, driver.AzureRouteTableMetadata{
		DisableBgpRoutePropagation: &disabled,
		Routes:                     []driver.AzureRoute{{Name: "out", AddressPrefix: "0.0.0.0/0", NextHopType: "VirtualAppliance", NextHopIPAddress: "10.0.1.9"}},
	}))

	_, err = m.CreateOrUpdateNetworkInterface(ctx, linkRG, "nic", driver.AzureNICConfig{
		IPConfigs: []driver.AzureIPConfig{{Name: "ipc", SubnetID: sub}},
	})
	require.NoError(t, err)

	refused := func(why string) {
		t.Helper()

		_, rerr := m.ListAzureEffectiveRoutes(ctx, linkRG, "nic")
		assert.True(t, cerrors.IsFailedPrecondition(rerr), why)
		assert.Equal(t, driver.AzureCodeEffectiveRoutesUnavailable, cerrors.ReasonOf(rerr), why)
	}

	refused("unattached")
	require.NoError(t, m.AttachNetworkInterface(ctx, linkRG, "nic", linkBase+"Microsoft.Compute/virtualMachines/VM"))

	vm := computedriver.Instance{ID: "vm-1", ResourceGroup: "RG-1", State: computedriver.StateStopped,
		PowerState: "deallocated", Tags: map[string]string{armVMNameTag: "vm"}}
	m.SetVMPower(fixedVMs{vm})
	refused("deallocated")

	vm.State, vm.PowerState = computedriver.StateRunning, "running"
	m.SetVMPower(fixedVMs{vm})

	routes, err := m.ListAzureEffectiveRoutes(ctx, linkRG, "nic")
	require.NoError(t, err)

	got := make([]string, 0, len(routes))
	for _, r := range routes {
		assert.True(t, r.DisableBgpRoutePropagation)
		got = append(got, r.Source+" "+r.AddressPrefix+" "+r.NextHopType+" "+r.NextHopIPAddress+" "+r.State)
	}

	assert.Equal(t, []string{
		"Default 10.0.0.0/16 VnetLocal  Active",
		"Default 0.0.0.0/0 Internet  Invalid",
		"Default 10.0.0.0/8 None  Active",
		"Default 172.16.0.0/12 None  Active",
		"Default 192.168.0.0/16 None  Active",
		"Default 100.64.0.0/10 None  Active",
		"User 0.0.0.0/0 VirtualAppliance 10.0.1.9 Active",
	}, got)

	_, err = m.ListAzureEffectiveRoutes(ctx, linkRG, "ghost")
	assert.True(t, cerrors.IsNotFound(err))
}

// TestDeleteVPCRemovesPrivateDNSLinks proves deleting a virtual network
// removes the private DNS links that point at it (as Azure does), so a zone
// delete afterwards is not refused over a link to a network that no longer
// exists — while links to live networks survive and keep refusing.
func TestDeleteVPCRemovesPrivateDNSLinks(t *testing.T) {
	ctx := context.Background()
	m, dns := newDNSMock(t, linkZone)

	makeVNet := func(name string) (string, string) {
		t.Helper()

		vn, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16", Tags: map[string]string{
			armVNetNameTag: name, armVNetRGTag: linkRG,
		}})
		require.NoError(t, err)

		armID := m.vnetID(ctx, vn.ID)
		require.NotEmpty(t, armID)

		return vn.ID, armID
	}

	link := func(name, vnetID string) {
		t.Helper()

		reg := false

		_, _, err := dns.CreateOrUpdateVirtualNetworkLink(ctx, linkRG, linkZone, name,
			pddriver.VirtualNetworkLink{VirtualNetworkID: vnetID, RegistrationEnabled: &reg})
		require.NoError(t, err)
	}

	vn1, id1 := makeVNet("vn-one")
	vn2, id2 := makeVNet("vn-two")

	link("l1", id1)
	link("l2", id2)

	// While both networks live, the zone delete is refused and the zone and
	// its links stay in place.
	err := dns.DeletePrivateZone(ctx, linkRG, linkZone)
	assert.True(t, cerrors.IsFailedPrecondition(err), "got %v, want FailedPrecondition", err)
	assert.Equal(t, pddriver.ReasonCannotDeleteResource, cerrors.ReasonOf(err))

	_, err = dns.GetPrivateZone(ctx, linkRG, linkZone)
	require.NoError(t, err)

	generation := dns.Generation()

	// Deleting vn1 removes only its link; the zone now counts one link and
	// the delete is still refused over the live vn2 link.
	require.NoError(t, m.DeleteVPC(ctx, vn1))

	_, err = dns.GetVirtualNetworkLink(ctx, linkRG, linkZone, "l1")
	assert.True(t, cerrors.IsNotFound(err), "link to deleted vnet still stored: %v", err)

	got, err := dns.GetVirtualNetworkLink(ctx, linkRG, linkZone, "l2")
	require.NoError(t, err)
	assert.Equal(t, id2, got.VirtualNetworkID)

	assert.Greater(t, dns.Generation(), generation, "removing links must advance the generation")

	zoneAfter, err := dns.GetPrivateZone(ctx, linkRG, linkZone)
	require.NoError(t, err)
	assert.Equal(t, int64(1), zoneAfter.NumberOfVirtualNetworkLinks)

	err = dns.DeletePrivateZone(ctx, linkRG, linkZone)
	assert.True(t, cerrors.IsFailedPrecondition(err), "got %v, want FailedPrecondition over live link", err)

	// Deleting vn2 removes the last link; the zone delete now succeeds.
	require.NoError(t, m.DeleteVPC(ctx, vn2))

	_, err = dns.GetVirtualNetworkLink(ctx, linkRG, linkZone, "l2")
	assert.True(t, cerrors.IsNotFound(err), "link to deleted vnet still stored: %v", err)

	require.NoError(t, dns.DeletePrivateZone(ctx, linkRG, linkZone))
}

// TestDeleteVPCRemovesPrivateDNSLinkFromOtherSubscription proves the sweep
// matches a link the way link creation accepts one: by resource group, type
// and name, ignoring the subscription. A link stored under another
// subscription (created through the server) still goes away with its vnet
// when the delete runs under a different default account.
func TestDeleteVPCRemovesPrivateDNSLinkFromOtherSubscription(t *testing.T) {
	ctx := context.Background()
	m, dns := newDNSMock(t, linkZone)

	vn, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16", Tags: map[string]string{
		armVNetNameTag: "vn-one", armVNetRGTag: linkRG,
	}})
	require.NoError(t, err)

	otherSubID := "/subscriptions/sub-other/resourceGroups/" + linkRG +
		"/providers/Microsoft.Network/virtualNetworks/vn-one"

	reg := false

	_, _, err = dns.CreateOrUpdateVirtualNetworkLink(ctx, linkRG, linkZone, "l1",
		pddriver.VirtualNetworkLink{VirtualNetworkID: otherSubID, RegistrationEnabled: &reg})
	require.NoError(t, err)

	require.NoError(t, m.DeleteVPC(ctx, vn.ID))

	_, err = dns.GetVirtualNetworkLink(ctx, linkRG, linkZone, "l1")
	assert.True(t, cerrors.IsNotFound(err), "link from another subscription still stored: %v", err)

	require.NoError(t, dns.DeletePrivateZone(ctx, linkRG, linkZone))
}

// recreatingDNS rewrites link l1 to target the first time a sweep lists the
// zone's links, returning the stale listing: the sweep must not delete the
// replacement, which now points at a live network.
type recreatingDNS struct {
	*privatedns.Mock

	target string
	done   bool
}

func (d *recreatingDNS) ListVirtualNetworkLinks(
	ctx context.Context, rg, zone string,
) ([]pddriver.VirtualNetworkLink, error) {
	links, err := d.Mock.ListVirtualNetworkLinks(ctx, rg, zone)
	if err != nil || d.done {
		return links, err
	}

	for _, l := range links {
		if l.Name != "l1" {
			continue
		}

		d.done = true

		// Another caller deletes l1 (to the vnet being deleted) and
		// recreates it pointing at a live vnet, after the sweep listed it.
		_ = d.Mock.DeleteVirtualNetworkLink(ctx, rg, zone, "l1")

		reg := false

		_, _, _ = d.Mock.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "l1",
			pddriver.VirtualNetworkLink{VirtualNetworkID: d.target, RegistrationEnabled: &reg})

		break
	}

	return links, err
}

// TestDeleteVPCKeepsRecreatedPrivateDNSLink proves the sweep deletes a link
// only while its current network is still the deleted vnet: a link rewritten
// to a live vnet after the sweep listed it survives the vnet delete.
func TestDeleteVPCKeepsRecreatedPrivateDNSLink(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	dns := privatedns.New(config.NewOptions())

	_, _, err := dns.CreateOrUpdatePrivateZone(ctx, linkRG, linkZone, pddriver.PrivateZone{Location: "global"})
	require.NoError(t, err)

	makeVNet := func(name string) (driverID, armID string) {
		t.Helper()

		vn, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16", Tags: map[string]string{
			armVNetNameTag: name, armVNetRGTag: linkRG,
		}})
		require.NoError(t, err)

		armID = m.vnetID(ctx, vn.ID)
		require.NotEmpty(t, armID)

		return vn.ID, armID
	}

	vn1, arm1 := makeVNet("vn-one")
	_, arm3 := makeVNet("vn-three")

	wrapped := &recreatingDNS{Mock: dns, target: arm3}
	m.SetPrivateDNS(wrapped)

	reg := false

	_, _, err = dns.CreateOrUpdateVirtualNetworkLink(ctx, linkRG, linkZone, "l1",
		pddriver.VirtualNetworkLink{VirtualNetworkID: arm1, RegistrationEnabled: &reg})
	require.NoError(t, err)

	require.NoError(t, m.DeleteVPC(ctx, vn1))

	got, err := dns.GetVirtualNetworkLink(ctx, linkRG, linkZone, "l1")
	require.NoError(t, err, "recreated link was deleted by the sweep")

	assert.Equal(t, arm3, got.VirtualNetworkID)
}
