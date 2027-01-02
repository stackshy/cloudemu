package vnet_test

import (
	"context"
	"errors"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

// Finding: a subnet CreateOrUpdate was create-only: re-PUTting an existing
// subnet with a new addressPrefix silently dropped the change (GET returned the
// old CIDR). Real ARM replaces the addressPrefix in place.
func TestSDKSubnetUpdateAddressPrefix(t *testing.T) {
	ts := newVNetServer(t)
	ctx := context.Background()
	opts := clientOpts(ts)

	vnets, _ := armnetwork.NewVirtualNetworksClient("sub-1", sdkconfig.AzureCredential(), opts)
	subnets, _ := armnetwork.NewSubnetsClient("sub-1", sdkconfig.AzureCredential(), opts)

	createTestVNet(t, ctx, vnets, "rg-1", "vnet-cidr", "10.0.0.0/16")

	p, err := subnets.BeginCreateOrUpdate(ctx, "rg-1", "vnet-cidr", "sn1", armnetwork.Subnet{
		Properties: &armnetwork.SubnetPropertiesFormat{AddressPrefix: to.Ptr("10.0.1.0/24")},
	}, nil)
	if err != nil {
		t.Fatalf("create subnet: %v", err)
	}

	pollDone(t, p)

	p2, err := subnets.BeginCreateOrUpdate(ctx, "rg-1", "vnet-cidr", "sn1", armnetwork.Subnet{
		Properties: &armnetwork.SubnetPropertiesFormat{AddressPrefix: to.Ptr("10.0.5.0/24")},
	}, nil)
	if err != nil {
		t.Fatalf("re-PUT subnet with new CIDR: %v", err)
	}

	pollDone(t, p2)

	got, err := subnets.Get(ctx, "rg-1", "vnet-cidr", "sn1", nil)
	if err != nil {
		t.Fatalf("subnet Get: %v", err)
	}

	if got.Properties == nil || got.Properties.AddressPrefix == nil || *got.Properties.AddressPrefix != "10.0.5.0/24" {
		t.Fatalf("subnet addressPrefix after re-PUT = %+v, want 10.0.5.0/24", got.Properties)
	}
}

// Finding: an associated NSG could never be removed: re-PUTting a subnet
// WITHOUT networkSecurityGroup left the association in place. Real ARM's
// CreateOrUpdate is a full replacement: an omitted networkSecurityGroup clears
// the association (the azurerm_subnet_network_security_group_association delete
// path).
func TestSDKSubnetNSGDisassociation(t *testing.T) {
	ts := newVNetServer(t)
	ctx := context.Background()
	opts := clientOpts(ts)

	vnets, _ := armnetwork.NewVirtualNetworksClient("sub-1", sdkconfig.AzureCredential(), opts)
	subnets, _ := armnetwork.NewSubnetsClient("sub-1", sdkconfig.AzureCredential(), opts)
	nsgs, _ := armnetwork.NewSecurityGroupsClient("sub-1", sdkconfig.AzureCredential(), opts)

	nsgP, err := nsgs.BeginCreateOrUpdate(ctx, "rg-1", "nsg-disassoc", armnetwork.SecurityGroup{
		Location: to.Ptr("eastus"),
	}, nil)
	if err != nil {
		t.Fatalf("create nsg: %v", err)
	}

	pollDone(t, nsgP)

	nsgID := "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Network/networkSecurityGroups/nsg-disassoc"

	createTestVNet(t, ctx, vnets, "rg-1", "vnet-disassoc", "10.0.0.0/16")

	p, err := subnets.BeginCreateOrUpdate(ctx, "rg-1", "vnet-disassoc", "sn1", armnetwork.Subnet{
		Properties: &armnetwork.SubnetPropertiesFormat{
			AddressPrefix:        to.Ptr("10.0.1.0/24"),
			NetworkSecurityGroup: &armnetwork.SecurityGroup{ID: to.Ptr(nsgID)},
		},
	}, nil)
	if err != nil {
		t.Fatalf("associate NSG: %v", err)
	}

	assoc := pollDone(t, p)
	if assoc.Properties == nil || assoc.Properties.NetworkSecurityGroup == nil {
		t.Fatal("subnet did not carry the NSG association after the first PUT")
	}

	// Re-PUT WITHOUT networkSecurityGroup: the association must be cleared.
	p2, err := subnets.BeginCreateOrUpdate(ctx, "rg-1", "vnet-disassoc", "sn1", armnetwork.Subnet{
		Properties: &armnetwork.SubnetPropertiesFormat{AddressPrefix: to.Ptr("10.0.1.0/24")},
	}, nil)
	if err != nil {
		t.Fatalf("re-PUT subnet without NSG: %v", err)
	}

	pollDone(t, p2)

	got, err := subnets.Get(ctx, "rg-1", "vnet-disassoc", "sn1", nil)
	if err != nil {
		t.Fatalf("subnet Get: %v", err)
	}

	if got.Properties != nil && got.Properties.NetworkSecurityGroup != nil {
		t.Fatalf("subnet NSG after disassociating re-PUT = %+v, want none", got.Properties.NetworkSecurityGroup)
	}
}

// Finding: deleting one side of a two-way VNet peering left the surviving
// reciprocal side stuck reporting Connected. Real ARM transitions the orphaned
// side to Disconnected.
func TestSDKPeeringDeleteDisconnectsReciprocal(t *testing.T) {
	ts := newVNetServer(t)
	ctx := context.Background()
	opts := clientOpts(ts)

	vnets, _ := armnetwork.NewVirtualNetworksClient("sub-1", sdkconfig.AzureCredential(), opts)
	peerings, _ := armnetwork.NewVirtualNetworkPeeringsClient("sub-1", sdkconfig.AzureCredential(), opts)

	createTestVNet(t, ctx, vnets, "rg-1", "vnet-a", "10.0.0.0/16")
	createTestVNet(t, ctx, vnets, "rg-1", "vnet-b", "10.1.0.0/16")

	vnetAID := "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Network/virtualNetworks/vnet-a"
	vnetBID := "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Network/virtualNetworks/vnet-b"

	pa, err := peerings.BeginCreateOrUpdate(ctx, "rg-1", "vnet-a", "a-to-b", armnetwork.VirtualNetworkPeering{
		Properties: &armnetwork.VirtualNetworkPeeringPropertiesFormat{
			RemoteVirtualNetwork: &armnetwork.SubResource{ID: to.Ptr(vnetBID)},
		},
	}, nil)
	if err != nil {
		t.Fatalf("create a-to-b: %v", err)
	}

	pollDone(t, pa)

	pb, err := peerings.BeginCreateOrUpdate(ctx, "rg-1", "vnet-b", "b-to-a", armnetwork.VirtualNetworkPeering{
		Properties: &armnetwork.VirtualNetworkPeeringPropertiesFormat{
			RemoteVirtualNetwork: &armnetwork.SubResource{ID: to.Ptr(vnetAID)},
		},
	}, nil)
	if err != nil {
		t.Fatalf("create b-to-a: %v", err)
	}

	pollDone(t, pb)

	// Delete the b-to-a side; the surviving a-to-b must become Disconnected.
	dp, err := peerings.BeginDelete(ctx, "rg-1", "vnet-b", "b-to-a", nil)
	if err != nil {
		t.Fatalf("delete b-to-a: %v", err)
	}

	pollDone(t, dp)

	aSide, err := peerings.Get(ctx, "rg-1", "vnet-a", "a-to-b", nil)
	if err != nil {
		t.Fatalf("Get a-to-b after reciprocal delete: %v", err)
	}

	if aSide.Properties == nil || aSide.Properties.PeeringState == nil ||
		*aSide.Properties.PeeringState != armnetwork.VirtualNetworkPeeringStateDisconnected {
		t.Fatalf("surviving peering state = %v, want Disconnected", aSide.Properties.PeeringState)
	}
}

// Finding: NSG references were resolved by name only, not resource-group
// scoped: a NIC in rgA could reference an NSG that exists only in rgB and be
// accepted. The reference must resolve within the NSG id's own resource group.
func TestSDKNICNSGCrossRGRejected(t *testing.T) {
	ts := newVNetServer(t)
	ctx := context.Background()
	opts := clientOpts(ts)

	vnets, _ := armnetwork.NewVirtualNetworksClient("sub-1", sdkconfig.AzureCredential(), opts)
	subnets, _ := armnetwork.NewSubnetsClient("sub-1", sdkconfig.AzureCredential(), opts)
	nsgs, _ := armnetwork.NewSecurityGroupsClient("sub-1", sdkconfig.AzureCredential(), opts)
	nics, _ := armnetwork.NewInterfacesClient("sub-1", sdkconfig.AzureCredential(), opts)

	// The NSG lives only in rgB.
	nsgP, err := nsgs.BeginCreateOrUpdate(ctx, "rg-b", "nsg-x", armnetwork.SecurityGroup{
		Location: to.Ptr("eastus"),
	}, nil)
	if err != nil {
		t.Fatalf("create nsg in rg-b: %v", err)
	}

	pollDone(t, nsgP)

	createTestVNet(t, ctx, vnets, "rg-a", "vnet-a", "10.0.0.0/16")

	subP, err := subnets.BeginCreateOrUpdate(ctx, "rg-a", "vnet-a", "default", armnetwork.Subnet{
		Properties: &armnetwork.SubnetPropertiesFormat{AddressPrefix: to.Ptr("10.0.1.0/24")},
	}, nil)
	if err != nil {
		t.Fatalf("create subnet: %v", err)
	}

	pollDone(t, subP)

	subnetID := "/subscriptions/sub-1/resourceGroups/rg-a/providers/Microsoft.Network/" +
		"virtualNetworks/vnet-a/subnets/default"

	// The NIC in rg-a references the NSG by its rg-a id, where it does not exist.
	badNSGID := "/subscriptions/sub-1/resourceGroups/rg-a/providers/Microsoft.Network/networkSecurityGroups/nsg-x"

	_, err = nics.BeginCreateOrUpdate(ctx, "rg-a", "nic-x", armnetwork.Interface{
		Location: to.Ptr("eastus"),
		Properties: &armnetwork.InterfacePropertiesFormat{
			NetworkSecurityGroup: &armnetwork.SecurityGroup{ID: to.Ptr(badNSGID)},
			IPConfigurations: []*armnetwork.InterfaceIPConfiguration{{
				Name: to.Ptr("ipconfig1"),
				Properties: &armnetwork.InterfaceIPConfigurationPropertiesFormat{
					Subnet: &armnetwork.Subnet{ID: to.Ptr(subnetID)},
				},
			}},
		},
	}, nil)
	if err == nil {
		t.Fatal("NIC referencing an NSG absent in its own RG: want error, got nil")
	}

	if got := respStatus(t, err); got != 404 {
		t.Fatalf("cross-RG NSG reference: status = %d, want 404", got)
	}
}

// Companion to TestSDKNICNSGCrossRGRejected: a subnet in rg-a referencing an
// NSG that exists only in rg-b must likewise be rejected as not found.
func TestSDKSubnetNSGCrossRGRejected(t *testing.T) {
	ts := newVNetServer(t)
	ctx := context.Background()
	opts := clientOpts(ts)

	vnets, _ := armnetwork.NewVirtualNetworksClient("sub-1", sdkconfig.AzureCredential(), opts)
	subnets, _ := armnetwork.NewSubnetsClient("sub-1", sdkconfig.AzureCredential(), opts)
	nsgs, _ := armnetwork.NewSecurityGroupsClient("sub-1", sdkconfig.AzureCredential(), opts)

	nsgP, err := nsgs.BeginCreateOrUpdate(ctx, "rg-b", "nsg-y", armnetwork.SecurityGroup{
		Location: to.Ptr("eastus"),
	}, nil)
	if err != nil {
		t.Fatalf("create nsg in rg-b: %v", err)
	}

	pollDone(t, nsgP)

	createTestVNet(t, ctx, vnets, "rg-a", "vnet-sub", "10.0.0.0/16")

	badNSGID := "/subscriptions/sub-1/resourceGroups/rg-a/providers/Microsoft.Network/networkSecurityGroups/nsg-y"

	_, err = subnets.BeginCreateOrUpdate(ctx, "rg-a", "vnet-sub", "default", armnetwork.Subnet{
		Properties: &armnetwork.SubnetPropertiesFormat{
			AddressPrefix:        to.Ptr("10.0.1.0/24"),
			NetworkSecurityGroup: &armnetwork.SecurityGroup{ID: to.Ptr(badNSGID)},
		},
	}, nil)
	if err == nil {
		t.Fatal("subnet referencing an NSG absent in its own RG: want error, got nil")
	}

	if got := respStatus(t, err); got != 404 {
		t.Fatalf("cross-RG NSG reference: status = %d, want 404", got)
	}
}

// A virtual network PUT with a subnet Azure can't create changes nothing: a new
// network is not stored, and an existing one keeps its tags and subnets.
func TestSDKVNetPutRefusedSubnetChangesNothing(t *testing.T) {
	ts := newVNetServer(t)
	ctx := context.Background()

	vnets, err := armnetwork.NewVirtualNetworksClient("sub-1", sdkconfig.AzureCredential(), clientOpts(ts))
	if err != nil {
		t.Fatal(err)
	}

	space := &armnetwork.AddressSpace{AddressPrefixes: []*string{to.Ptr("10.5.0.0/16")}}

	put := func(name, env string, space *armnetwork.AddressSpace, subnets map[string]*string) error {
		body := armnetwork.VirtualNetwork{
			Location:   to.Ptr("eastus"),
			Tags:       map[string]*string{"env": to.Ptr(env)},
			Properties: &armnetwork.VirtualNetworkPropertiesFormat{AddressSpace: space},
		}

		for _, sn := range []string{"kept", "good", "bad"} {
			if cidr, ok := subnets[sn]; ok {
				body.Properties.Subnets = append(body.Properties.Subnets,
					&armnetwork.Subnet{Name: to.Ptr(sn), Properties: &armnetwork.SubnetPropertiesFormat{AddressPrefix: cidr}})
			}
		}

		_, err := vnets.BeginCreateOrUpdate(ctx, "rg-1", name, body, nil)

		return err
	}

	wantRefused := func(what string, err error, status int, code string) {
		t.Helper()

		var respErr *azcore.ResponseError
		if !errors.As(err, &respErr) || respErr.StatusCode != status || respErr.ErrorCode != code {
			t.Fatalf("%s: want %d %s, got %v", what, status, code, err)
		}
	}

	wantExisting := func(what, env string) {
		t.Helper()

		got, err := vnets.Get(ctx, "rg-1", "existing", nil)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}

		subnets := got.Properties.Subnets
		if len(got.Tags) != 1 || *got.Tags["env"] != env || len(subnets) != 1 ||
			*subnets[0].Name != "kept" || *subnets[0].Properties.AddressPrefix != "10.5.9.0/24" {
			t.Fatalf("%s: tags %v and %d subnets, want env=%s and the subnet kept", what, got.Tags, len(subnets), env)
		}
	}

	if err := put("existing", "old", space, map[string]*string{"kept": to.Ptr("10.5.9.0/24")}); err != nil {
		t.Fatal(err)
	}

	wantExisting("before", "old")

	for what, bad := range map[string]struct {
		cidr *string
		code string
	}{
		"smaller than /29": {to.Ptr("10.5.0.0/30"), "InvalidParameter"},
		"host bits":        {to.Ptr("10.5.0.5/24"), "InvalidCIDRNotation"},
		"no prefix":        {nil, "InvalidParameter"},
		"overlapping":      {to.Ptr("10.5.1.128/25"), "NetcfgSubnetRangesOverlap"},
		"outside":          {to.Ptr("10.9.0.0/24"), "NetcfgSubnetRangeOutsideVnet"},
	} {
		subnets := map[string]*string{"good": to.Ptr("10.5.1.0/24"), "bad": bad.cidr}

		wantRefused(what+" in a new network", put("new", "new", space, subnets), 400, bad.code)

		_, err := vnets.Get(ctx, "rg-1", "new", nil)
		wantRefused(what+": get the refused network", err, 404, "ResourceNotFound")

		wantRefused(what+" in an existing network", put("existing", "new", space, subnets), 400, bad.code)
		wantRefused(what+" without an address space", put("existing", "new", nil, subnets), 400, bad.code)
		wantExisting(what, "old")
	}

	// A stored subnet named without a prefix is checked with the one it has.
	wantRefused("overlapping a stored subnet", put("existing", "new", space,
		map[string]*string{"kept": nil, "bad": to.Ptr("10.5.9.128/25")}), 400, "NetcfgSubnetRangesOverlap")
	wantRefused("leaving out a stored subnet", put("existing", "new",
		&armnetwork.AddressSpace{AddressPrefixes: []*string{to.Ptr("10.6.0.0/16")}},
		map[string]*string{"kept": nil}), 400, "NetcfgSubnetRangeOutsideVnet")
	wantExisting("stored subnet without a prefix", "old")

	// A stored subnet named without a prefix keeps the one it has.
	if err := put("existing", "new", space, map[string]*string{"kept": nil}); err != nil {
		t.Fatalf("stored subnet without a prefix: %v", err)
	}

	wantExisting("after", "new")
}

// A virtual network PUT without an address space keeps the whole space the
// network has, and its subnets are held to that space.
func TestSDKVNetPutWithoutAddressSpaceKeepsIt(t *testing.T) {
	ts := newVNetServer(t)
	ctx := context.Background()

	vnets, err := armnetwork.NewVirtualNetworksClient("sub-1", sdkconfig.AzureCredential(), clientOpts(ts))
	if err != nil {
		t.Fatal(err)
	}

	put := func(space *armnetwork.AddressSpace, cidr string) error {
		_, err := vnets.BeginCreateOrUpdate(ctx, "rg-1", "two-ranges", armnetwork.VirtualNetwork{
			Location: to.Ptr("eastus"),
			Properties: &armnetwork.VirtualNetworkPropertiesFormat{
				AddressSpace: space,
				Subnets: []*armnetwork.Subnet{
					{Name: to.Ptr("s"), Properties: &armnetwork.SubnetPropertiesFormat{AddressPrefix: to.Ptr(cidr)}},
				},
			},
		}, nil)

		return err
	}

	space := &armnetwork.AddressSpace{AddressPrefixes: []*string{to.Ptr("10.5.0.0/16"), to.Ptr("10.6.0.0/16")}}
	if err := put(space, "10.5.1.0/24"); err != nil {
		t.Fatal(err)
	}

	if err := put(nil, "10.6.1.0/24"); err != nil {
		t.Fatalf("subnet in the second range: %v", err)
	}

	got, err := vnets.Get(ctx, "rg-1", "two-ranges", nil)
	if err != nil {
		t.Fatal(err)
	}

	prefixes := got.Properties.AddressSpace.AddressPrefixes
	if len(prefixes) != 2 || *prefixes[0] != "10.5.0.0/16" || *prefixes[1] != "10.6.0.0/16" {
		t.Fatalf("got %d address prefixes, want both ranges kept", len(prefixes))
	}

	subnets := got.Properties.Subnets
	if len(subnets) != 1 || *subnets[0].Name != "s" || *subnets[0].Properties.AddressPrefix != "10.6.1.0/24" {
		t.Fatalf("got %d subnets, want only s, moved to 10.6.1.0/24", len(subnets))
	}
}
