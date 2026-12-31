package vnet_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// A create answers 201 and a replace 200, both with Azure-AsyncOperation, for
// top-level resources and children alike; the SDK poller completes either way.
func TestSDKCreateAnswers201UpdateAnswers200(t *testing.T) {
	ts := newParityServer(t)
	vnets, _ := armnetwork.NewVirtualNetworksClient("sub-1", sdkconfig.AzureCredential(), clientOpts(ts))
	subnets, _ := armnetwork.NewSubnetsClient("sub-1", sdkconfig.AzureCredential(), clientOpts(ts))

	body := armnetwork.VirtualNetwork{
		Location: to.Ptr("eastus"),
		Properties: &armnetwork.VirtualNetworkPropertiesFormat{
			AddressSpace: &armnetwork.AddressSpace{AddressPrefixes: []*string{to.Ptr("10.0.0.0/16")}},
		},
	}

	for i, want := range []int{http.StatusCreated, http.StatusOK} {
		var raw *http.Response

		ctx := runtime.WithCaptureResponse(context.Background(), &raw)

		p, err := vnets.BeginCreateOrUpdate(ctx, "rg-1", "vn", body, nil)
		if err != nil {
			t.Fatalf("put %d: %v", i, err)
		}

		if raw.StatusCode != want || raw.Header.Get("Azure-AsyncOperation") == "" {
			t.Fatalf("put %d: status %d async %q, want %d with Azure-AsyncOperation",
				i, raw.StatusCode, raw.Header.Get("Azure-AsyncOperation"), want)
		}

		if _, err := p.PollUntilDone(context.Background(), nil); err != nil {
			t.Fatalf("poll %d: %v", i, err)
		}
	}

	var raw *http.Response

	ctx := runtime.WithCaptureResponse(context.Background(), &raw)

	if _, err := subnets.BeginCreateOrUpdate(ctx, "rg-1", "vn", "s", armnetwork.Subnet{
		Properties: &armnetwork.SubnetPropertiesFormat{AddressPrefix: to.Ptr("10.0.1.0/24")},
	}, nil); err != nil {
		t.Fatal(err)
	}

	if raw.StatusCode != http.StatusCreated {
		t.Fatalf("subnet create status %d, want 201", raw.StatusCode)
	}
}

// An empty collection lists as [], not null.
func TestEmptyNetworkListsAreArrays(t *testing.T) {
	ts := newParityServer(t)

	for _, typ := range []string{
		"virtualNetworks", "networkSecurityGroups", "publicIPAddresses", "routeTables", "natGateways", "ipGroups",
	} {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+parityBase+typ+"?api-version=2024-05-01", nil)

		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}

		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()

		if !strings.Contains(string(b), `"value":[]`) {
			t.Errorf("%s: body %s, want value []", typ, b)
		}
	}
}

// Security rule priority violations answer ARM's SecurityRule* codes.
func TestSDKSecurityRulePriorityCodes(t *testing.T) {
	ts := newParityServer(t)
	ctx := context.Background()
	nsgs, _ := armnetwork.NewSecurityGroupsClient("sub-1", sdkconfig.AzureCredential(), clientOpts(ts))
	rules, _ := armnetwork.NewSecurityRulesClient("sub-1", sdkconfig.AzureCredential(), clientOpts(ts))

	p, err := nsgs.BeginCreateOrUpdate(ctx, "rg-1", "nsg", armnetwork.SecurityGroup{Location: to.Ptr("eastus")}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := p.PollUntilDone(ctx, nil); err != nil {
		t.Fatal(err)
	}

	put := func(name string, prio int32) error {
		_, err := rules.BeginCreateOrUpdate(ctx, "rg-1", "nsg", name, armnetwork.SecurityRule{
			Properties: &armnetwork.SecurityRulePropertiesFormat{
				Priority: to.Ptr(prio), Direction: to.Ptr(armnetwork.SecurityRuleDirectionInbound),
				Access: to.Ptr(armnetwork.SecurityRuleAccessAllow), Protocol: to.Ptr(armnetwork.SecurityRuleProtocolTCP),
				SourcePortRange: to.Ptr("*"), DestinationPortRange: to.Ptr("22"),
				SourceAddressPrefix: to.Ptr("*"), DestinationAddressPrefix: to.Ptr("*"),
			},
		}, nil)

		return err
	}

	if err := put("a", 100); err != nil {
		t.Fatal(err)
	}

	if err := put("b", 100); err == nil || errCode(t, err) != "SecurityRuleConflict" {
		t.Fatalf("duplicate priority: want SecurityRuleConflict, got %v", err)
	}

	if err := put("c", 4097); err == nil || errCode(t, err) != "SecurityRuleInvalidPriority" {
		t.Fatalf("out of range: want SecurityRuleInvalidPriority, got %v", err)
	}
}

// A rule with a protocol or port that does not exist is refused, both alone and
// inside its group.
func TestSDKSecurityRuleUnknownValues(t *testing.T) {
	ctx := context.Background()

	wantBadRequest := func(t *testing.T, err error) {
		t.Helper()

		var re *azcore.ResponseError
		if !errors.As(err, &re) || re.StatusCode != http.StatusBadRequest {
			t.Fatalf("want status 400, got %v", err)
		}
	}

	for _, tc := range []struct{ name, protocol, port string }{
		{"protocol Foo", "Foo", "22"},
		{"port 70000", "Tcp", "70000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts := newParityServer(t)
			nsgs, _ := armnetwork.NewSecurityGroupsClient("sub-1", sdkconfig.AzureCredential(), clientOpts(ts))
			rules, _ := armnetwork.NewSecurityRulesClient("sub-1", sdkconfig.AzureCredential(), clientOpts(ts))

			props := &armnetwork.SecurityRulePropertiesFormat{
				Priority: to.Ptr(int32(100)), Direction: to.Ptr(armnetwork.SecurityRuleDirectionInbound),
				Access: to.Ptr(armnetwork.SecurityRuleAccessAllow), Protocol: to.Ptr(armnetwork.SecurityRuleProtocol(tc.protocol)),
				SourcePortRange: to.Ptr("*"), DestinationPortRange: to.Ptr(tc.port),
				SourceAddressPrefix: to.Ptr("*"), DestinationAddressPrefix: to.Ptr("*"),
			}

			_, err := nsgs.BeginCreateOrUpdate(ctx, "rg-1", "nsg", armnetwork.SecurityGroup{
				Location: to.Ptr("eastus"),
				Properties: &armnetwork.SecurityGroupPropertiesFormat{
					SecurityRules: []*armnetwork.SecurityRule{{Name: to.Ptr("a"), Properties: props}},
				},
			}, nil)
			wantBadRequest(t, err)

			p, err := nsgs.BeginCreateOrUpdate(ctx, "rg-1", "nsg", armnetwork.SecurityGroup{Location: to.Ptr("eastus")}, nil)
			if err != nil {
				t.Fatal(err)
			}

			if _, err := p.PollUntilDone(ctx, nil); err != nil {
				t.Fatal(err)
			}

			_, err = rules.BeginCreateOrUpdate(ctx, "rg-1", "nsg", "a", armnetwork.SecurityRule{Properties: props}, nil)
			wantBadRequest(t, err)
		})
	}
}

// Shrinking a VNet's address space below a kept subnet is refused, and the
// VNet keeps its old space.
func TestSDKVNetSpaceMustContainSubnets(t *testing.T) {
	ts := newParityServer(t)
	ctx := context.Background()
	vnets, _ := armnetwork.NewVirtualNetworksClient("sub-1", sdkconfig.AzureCredential(), clientOpts(ts))
	subnets, _ := armnetwork.NewSubnetsClient("sub-1", sdkconfig.AzureCredential(), clientOpts(ts))

	createTestVNet(t, ctx, vnets, "rg-1", "vn", "10.0.0.0/16")

	sp, err := subnets.BeginCreateOrUpdate(ctx, "rg-1", "vn", "s", armnetwork.Subnet{
		Properties: &armnetwork.SubnetPropertiesFormat{AddressPrefix: to.Ptr("10.0.1.0/24")},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := sp.PollUntilDone(ctx, nil); err != nil {
		t.Fatal(err)
	}

	_, err = vnets.BeginCreateOrUpdate(ctx, "rg-1", "vn", armnetwork.VirtualNetwork{
		Location: to.Ptr("eastus"),
		Properties: &armnetwork.VirtualNetworkPropertiesFormat{
			AddressSpace: &armnetwork.AddressSpace{AddressPrefixes: []*string{to.Ptr("10.9.0.0/16")}},
		},
	}, nil)
	if err == nil || errCode(t, err) != "NetcfgSubnetRangeOutsideVnet" {
		t.Fatalf("want NetcfgSubnetRangeOutsideVnet, got %v", err)
	}

	got, err := vnets.Get(ctx, "rg-1", "vn", nil)
	if err != nil {
		t.Fatal(err)
	}

	if p := *got.Properties.AddressSpace.AddressPrefixes[0]; p != "10.0.0.0/16" {
		t.Fatalf("address space changed to %s after a refused PUT", p)
	}
}

// Peering two VNets with overlapping address spaces is refused.
func TestSDKPeeringOverlapRefused(t *testing.T) {
	ts := newParityServer(t)
	ctx := context.Background()
	vnets, _ := armnetwork.NewVirtualNetworksClient("sub-1", sdkconfig.AzureCredential(), clientOpts(ts))
	peerings, _ := armnetwork.NewVirtualNetworkPeeringsClient("sub-1", sdkconfig.AzureCredential(), clientOpts(ts))

	createTestVNet(t, ctx, vnets, "rg-1", "a", "10.0.0.0/16")
	createTestVNet(t, ctx, vnets, "rg-1", "b", "10.0.128.0/17")
	createTestVNet(t, ctx, vnets, "rg-1", "c", "10.1.0.0/16")

	peer := func(remote string) error {
		_, err := peerings.BeginCreateOrUpdate(ctx, "rg-1", "a", "to-"+remote, armnetwork.VirtualNetworkPeering{
			Properties: &armnetwork.VirtualNetworkPeeringPropertiesFormat{
				RemoteVirtualNetwork: &armnetwork.SubResource{ID: to.Ptr(strings.TrimSuffix(parityBase, "/") +
					"/virtualNetworks/" + remote)},
			},
		}, nil)

		return err
	}

	if err := peer("b"); err == nil || errCode(t, err) != "VnetAddressSpacesOverlap" {
		t.Fatalf("overlap: want VnetAddressSpacesOverlap, got %v", err)
	}

	if err := peer("c"); err != nil {
		t.Fatalf("disjoint peering: %v", err)
	}
}

// The effective route table lists the VNet's system routes and the subnet's
// user routes, the user default route overriding the Internet one.
func TestSDKEffectiveRouteTable(t *testing.T) {
	p := cloudemu.NewAzure()
	ts := httptest.NewTLSServer(azureserver.New(azureserver.Drivers{Network: p.VNet, LB: p.LB}))
	t.Cleanup(ts.Close)
	ensureRG(t, ts, "sub-1", "rg-1")

	ctx := context.Background()
	opts := clientOpts(ts)
	vnets, _ := armnetwork.NewVirtualNetworksClient("sub-1", sdkconfig.AzureCredential(), opts)
	subnets, _ := armnetwork.NewSubnetsClient("sub-1", sdkconfig.AzureCredential(), opts)
	rts, _ := armnetwork.NewRouteTablesClient("sub-1", sdkconfig.AzureCredential(), opts)
	nics, _ := armnetwork.NewInterfacesClient("sub-1", sdkconfig.AzureCredential(), opts)

	createTestVNet(t, ctx, vnets, "rg-1", "vn", "10.0.0.0/16")

	rp, err := rts.BeginCreateOrUpdate(ctx, "rg-1", "rt", armnetwork.RouteTable{
		Location: to.Ptr("eastus"),
		Properties: &armnetwork.RouteTablePropertiesFormat{Routes: []*armnetwork.Route{{
			Name: to.Ptr("default"),
			Properties: &armnetwork.RoutePropertiesFormat{
				AddressPrefix: to.Ptr("0.0.0.0/0"), NextHopType: to.Ptr(armnetwork.RouteNextHopTypeVirtualAppliance),
				NextHopIPAddress: to.Ptr("10.0.1.4"),
			},
		}}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	rt, err := rp.PollUntilDone(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}

	sp, err := subnets.BeginCreateOrUpdate(ctx, "rg-1", "vn", "s", armnetwork.Subnet{
		Properties: &armnetwork.SubnetPropertiesFormat{
			AddressPrefix: to.Ptr("10.0.1.0/24"), RouteTable: &armnetwork.RouteTable{ID: rt.ID},
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	sub, err := sp.PollUntilDone(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}

	np, err := nics.BeginCreateOrUpdate(ctx, "rg-1", "nic", armnetwork.Interface{
		Location: to.Ptr("eastus"),
		Properties: &armnetwork.InterfacePropertiesFormat{IPConfigurations: []*armnetwork.InterfaceIPConfiguration{{
			Name:       to.Ptr("ipc"),
			Properties: &armnetwork.InterfaceIPConfigurationPropertiesFormat{Subnet: &armnetwork.Subnet{ID: sub.ID}},
		}}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := np.PollUntilDone(ctx, nil); err != nil {
		t.Fatal(err)
	}

	if _, err := nics.BeginGetEffectiveRouteTable(ctx, "rg-1", "nic", nil); err == nil || errCode(t, err) != "BadRequest" {
		t.Fatalf("effective routes of an unattached NIC: %v", err)
	}

	if err := p.VNet.AttachNetworkInterface(ctx, "rg-1", "nic",
		"/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Compute/virtualMachines/vm"); err != nil {
		t.Fatal(err)
	}

	ep, err := nics.BeginGetEffectiveRouteTable(ctx, "rg-1", "nic", nil)
	if err != nil {
		t.Fatal(err)
	}

	res, err := ep.PollUntilDone(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}

	got := map[string]string{}

	for _, r := range res.Value {
		key := string(*r.Source) + " " + *r.AddressPrefix[0] + " " + string(*r.NextHopType)
		got[key] = string(*r.State)
	}

	want := map[string]string{
		"Default 10.0.0.0/16 VnetLocal":   "Active",
		"Default 0.0.0.0/0 Internet":      "Invalid",
		"Default 10.0.0.0/8 None":         "Active",
		"User 0.0.0.0/0 VirtualAppliance": "Active",
		"Default 100.64.0.0/10 None":      "Active",
		"Default 192.168.0.0/16 None":     "Active",
		"Default 172.16.0.0/12 None":      "Active",
	}

	for k, v := range want {
		if got[k] != v {
			t.Errorf("route %q state %q, want %q (all: %v)", k, got[k], v, got)
		}
	}

	_, err = subnets.BeginDelete(ctx, "rg-1", "vn", "s", nil)
	if err == nil || errCode(t, err) != "InUseSubnetCannotBeDeleted" ||
		!strings.Contains(err.Error(), "networkInterfaces/nic/ipConfigurations/ipc") {
		t.Fatalf("in-use subnet delete: %v", err)
	}
}

// A private endpoint's DNS zone groups are created, listed, replaced and
// deleted through PrivateDNSZoneGroupsClient, and survive an endpoint PUT.
func TestSDKPrivateDNSZoneGroups(t *testing.T) {
	ts := newParityServer(t)
	ctx := context.Background()
	opts := clientOpts(ts)
	vnets, _ := armnetwork.NewVirtualNetworksClient("sub-1", sdkconfig.AzureCredential(), opts)
	subnets, _ := armnetwork.NewSubnetsClient("sub-1", sdkconfig.AzureCredential(), opts)
	pes, _ := armnetwork.NewPrivateEndpointsClient("sub-1", sdkconfig.AzureCredential(), opts)
	groups, _ := armnetwork.NewPrivateDNSZoneGroupsClient("sub-1", sdkconfig.AzureCredential(), opts)

	createTestVNet(t, ctx, vnets, "rg-1", "vn", "10.0.0.0/16")

	sp, _ := subnets.BeginCreateOrUpdate(ctx, "rg-1", "vn", "s", armnetwork.Subnet{
		Properties: &armnetwork.SubnetPropertiesFormat{AddressPrefix: to.Ptr("10.0.1.0/24")},
	}, nil)

	sub, err := sp.PollUntilDone(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}

	zone := "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Network/privateDnsZones/privatelink.blob.core.windows.net"
	if code, body := rawPUT(t, ts, "Microsoft.Network/privateDnsZones/"+blobZone, `{"location":"global"}`); code >= 300 {
		t.Fatalf("zone: %d %s", code, body)
	}

	pe := armnetwork.PrivateEndpoint{
		Location: to.Ptr("eastus"),
		Properties: &armnetwork.PrivateEndpointProperties{
			Subnet: &armnetwork.Subnet{ID: sub.ID},
			PrivateLinkServiceConnections: []*armnetwork.PrivateLinkServiceConnection{{
				Name: to.Ptr("c"),
				Properties: &armnetwork.PrivateLinkServiceConnectionProperties{
					PrivateLinkServiceID: to.Ptr("/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Storage/storageAccounts/sa"),
					GroupIDs:             []*string{to.Ptr("blob")},
				},
			}},
		},
	}

	putPE := func() {
		p, perr := pes.BeginCreateOrUpdate(ctx, "rg-1", "pe", pe, nil)
		if perr != nil {
			t.Fatal(perr)
		}

		if _, perr = p.PollUntilDone(ctx, nil); perr != nil {
			t.Fatal(perr)
		}
	}

	putPE()

	gp, err := groups.BeginCreateOrUpdate(ctx, "rg-1", "pe", "default", armnetwork.PrivateDNSZoneGroup{
		Properties: &armnetwork.PrivateDNSZoneGroupPropertiesFormat{
			PrivateDNSZoneConfigs: []*armnetwork.PrivateDNSZoneConfig{{
				Name: to.Ptr("blob"), Properties: &armnetwork.PrivateDNSZonePropertiesFormat{PrivateDNSZoneID: to.Ptr(zone)},
			}},
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	g, err := gp.PollUntilDone(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}

	if *g.Properties.PrivateDNSZoneConfigs[0].Properties.PrivateDNSZoneID != zone {
		t.Fatalf("zone id = %s", *g.Properties.PrivateDNSZoneConfigs[0].Properties.PrivateDNSZoneID)
	}

	putPE()

	if _, err := groups.Get(ctx, "rg-1", "pe", "default", nil); err != nil {
		t.Fatalf("group lost after endpoint PUT: %v", err)
	}

	_, err = groups.BeginCreateOrUpdate(ctx, "rg-1", "pe", "bad", armnetwork.PrivateDNSZoneGroup{
		Properties: &armnetwork.PrivateDNSZoneGroupPropertiesFormat{
			PrivateDNSZoneConfigs: []*armnetwork.PrivateDNSZoneConfig{{Name: to.Ptr("x"),
				Properties: &armnetwork.PrivateDNSZonePropertiesFormat{}}},
		},
	}, nil)
	if err == nil {
		t.Fatal("group without privateDnsZoneId accepted")
	}

	pager := groups.NewListPager("pe", "rg-1", nil)

	page, err := pager.NextPage(ctx)
	if err != nil || len(page.Value) != 1 {
		t.Fatalf("list = %v, %v", page.Value, err)
	}

	dp, err := groups.BeginDelete(ctx, "rg-1", "pe", "default", nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := dp.PollUntilDone(ctx, nil); err != nil {
		t.Fatal(err)
	}

	if _, err := groups.Get(ctx, "rg-1", "pe", "default", nil); err == nil || errCode(t, err) != "ResourceNotFound" {
		t.Fatalf("get after delete: %v", err)
	}
}

// Child collections list as [] when empty, and an NSG lists its six default
// rules through DefaultSecurityRulesClient.
func TestEmptyChildListsAndDefaultRules(t *testing.T) {
	ts := newParityServer(t)
	ctx := context.Background()
	opts := clientOpts(ts)
	vnets, _ := armnetwork.NewVirtualNetworksClient("sub-1", sdkconfig.AzureCredential(), opts)
	nsgs, _ := armnetwork.NewSecurityGroupsClient("sub-1", sdkconfig.AzureCredential(), opts)
	defaults, _ := armnetwork.NewDefaultSecurityRulesClient("sub-1", sdkconfig.AzureCredential(), opts)

	createTestVNet(t, ctx, vnets, "rg-1", "vn", "10.0.0.0/16")

	p, err := nsgs.BeginCreateOrUpdate(ctx, "rg-1", "nsg", armnetwork.SecurityGroup{Location: to.Ptr("eastus")}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := p.PollUntilDone(ctx, nil); err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{"virtualNetworks/vn/subnets", "virtualNetworks/vn/virtualNetworkPeerings",
		"networkSecurityGroups/nsg/securityRules"} {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+parityBase+path+"?api-version=2024-05-01", nil)

		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}

		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()

		if !strings.Contains(string(b), `"value":[]`) {
			t.Errorf("%s: body %s, want value []", path, b)
		}
	}

	page, err := defaults.NewListPager("rg-1", "nsg", nil).NextPage(ctx)
	if err != nil || len(page.Value) != 6 {
		t.Fatalf("default rules = %d, %v", len(page.Value), err)
	}

	rule, err := defaults.Get(ctx, "rg-1", "nsg", "DenyAllInBound", nil)
	if err != nil || *rule.Properties.Priority != 65500 {
		t.Fatalf("DenyAllInBound = %+v, %v", rule.Properties, err)
	}
}
