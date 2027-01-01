package vnet_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

const parityBase = "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Network/"

func newParityServer(t *testing.T) *httptest.Server {
	t.Helper()

	p := cloudemu.NewAzure()
	ts := httptest.NewTLSServer(azureserver.New(azureserver.Drivers{Network: p.VNet, LB: p.LB, PrivateDNS: p.PrivateDNS}))
	t.Cleanup(ts.Close)

	ensureRG(t, ts, "sub-1", "rg-1")

	return ts
}

func errCode(t *testing.T, err error) string {
	t.Helper()

	var re *azcore.ResponseError
	if !errors.As(err, &re) {
		t.Fatalf("not a ResponseError: %v", err)
	}

	return re.ErrorCode
}

// Subnet CIDR violations answer the specific real ARM codes.
func TestSDKSubnetValidationCodes(t *testing.T) {
	ts := newParityServer(t)
	ctx := context.Background()
	vnets, _ := armnetwork.NewVirtualNetworksClient("sub-1", sdkconfig.AzureCredential(), clientOpts(ts))
	subnets, _ := armnetwork.NewSubnetsClient("sub-1", sdkconfig.AzureCredential(), clientOpts(ts))

	createTestVNet(t, ctx, vnets, "rg-1", "vn", "10.0.0.0/16")

	put := func(name, cidr string) error {
		p, err := subnets.BeginCreateOrUpdate(ctx, "rg-1", "vn", name, armnetwork.Subnet{
			Properties: &armnetwork.SubnetPropertiesFormat{AddressPrefix: to.Ptr(cidr)},
		}, nil)
		if err != nil {
			return err
		}

		_, err = p.PollUntilDone(ctx, nil)

		return err
	}

	if err := put("a", "10.0.1.0/24"); err != nil {
		t.Fatalf("valid subnet: %v", err)
	}

	err := put("outside", "192.168.0.0/24")
	if err == nil || errCode(t, err) != "NetcfgSubnetRangeOutsideVnet" {
		t.Fatalf("outside: want NetcfgSubnetRangeOutsideVnet, got %v", err)
	}

	err = put("overlap", "10.0.1.128/25")
	if err == nil || errCode(t, err) != "NetcfgSubnetRangesOverlap" {
		t.Fatalf("overlap: want NetcfgSubnetRangesOverlap, got %v", err)
	}

	// Refused for a new subnet and for the existing one, which keeps its prefix.
	for cidr, code := range map[string]string{
		"10.0.202.5/24": "InvalidCIDRNotation",
		"10.0.200.0/30": "InvalidParameter",
		"10.0.201.0/32": "InvalidParameter",
	} {
		var respErr *azcore.ResponseError

		for _, name := range []string{"new", "a"} {
			if err := put(name, cidr); !errors.As(err, &respErr) || respErr.StatusCode != 400 || respErr.ErrorCode != code {
				t.Fatalf("%s as %s: want 400 %s, got %v", cidr, name, code, err)
			}
		}

		if _, err := subnets.Get(ctx, "rg-1", "vn", "new", nil); !errors.As(err, &respErr) || respErr.StatusCode != 404 {
			t.Fatalf("%s: a refused subnet must not exist, got %v", cidr, err)
		}

		got, err := subnets.Get(ctx, "rg-1", "vn", "a", nil)
		if err != nil || *got.Properties.AddressPrefix != "10.0.1.0/24" {
			t.Fatalf("%s: a refused update must keep the subnet, got %+v, %v", cidr, got.Properties, err)
		}
	}

	if err := put("smallest", "10.0.200.0/29"); err != nil {
		t.Fatalf("the smallest subnet: %v", err)
	}
}

func parityNICBody(pools []*armnetwork.BackendAddressPool) armnetwork.Interface {
	return armnetwork.Interface{
		Location: to.Ptr("eastus"),
		Properties: &armnetwork.InterfacePropertiesFormat{
			IPConfigurations: []*armnetwork.InterfaceIPConfiguration{{
				Name: to.Ptr("ip1"),
				Properties: &armnetwork.InterfaceIPConfigurationPropertiesFormat{
					Subnet:                          &armnetwork.Subnet{ID: to.Ptr(parityBase + "virtualNetworks/vn/subnets/s1")},
					LoadBalancerBackendAddressPools: pools,
				},
			}},
		},
	}
}

func parityVNetWithSubnet(t *testing.T, ts *httptest.Server) {
	t.Helper()

	ctx := context.Background()
	vnets, _ := armnetwork.NewVirtualNetworksClient("sub-1", sdkconfig.AzureCredential(), clientOpts(ts))

	vp, err := vnets.BeginCreateOrUpdate(ctx, "rg-1", "vn", armnetwork.VirtualNetwork{
		Location: to.Ptr("eastus"),
		Properties: &armnetwork.VirtualNetworkPropertiesFormat{
			AddressSpace: &armnetwork.AddressSpace{AddressPrefixes: []*string{to.Ptr("10.0.0.0/16")}},
			Subnets: []*armnetwork.Subnet{{
				Name:       to.Ptr("s1"),
				Properties: &armnetwork.SubnetPropertiesFormat{AddressPrefix: to.Ptr("10.0.1.0/24")},
			}},
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	pollDone(t, vp)
}

// ipConfigurations list/get return the ipConfiguration items, not the NIC.
func TestSDKNICIPConfigurationsListAndGet(t *testing.T) {
	ts := newParityServer(t)
	ctx := context.Background()
	nics, _ := armnetwork.NewInterfacesClient("sub-1", sdkconfig.AzureCredential(), clientOpts(ts))
	cfgs, _ := armnetwork.NewInterfaceIPConfigurationsClient("sub-1", sdkconfig.AzureCredential(), clientOpts(ts))

	parityVNetWithSubnet(t, ts)

	np, err := nics.BeginCreateOrUpdate(ctx, "rg-1", "nic1", parityNICBody(nil), nil)
	if err != nil {
		t.Fatal(err)
	}

	pollDone(t, np)

	page, err := cfgs.NewListPager("rg-1", "nic1", nil).NextPage(ctx)
	if err != nil {
		t.Fatalf("list ipConfigurations: %v", err)
	}

	if len(page.Value) != 1 || deref(page.Value[0].Name) != "ip1" {
		t.Fatalf("list = %+v, want one item ip1", page.Value)
	}

	got, err := cfgs.Get(ctx, "rg-1", "nic1", "ip1", nil)
	if err != nil {
		t.Fatalf("get ipConfiguration: %v", err)
	}

	if deref(got.Name) != "ip1" || !strings.HasSuffix(deref(got.ID), "/networkInterfaces/nic1/ipConfigurations/ip1") {
		t.Fatalf("get = name %q id %q", deref(got.Name), deref(got.ID))
	}

	if _, err = cfgs.Get(ctx, "rg-1", "nic1", "missing", nil); err == nil {
		t.Fatal("get missing ipConfiguration: want error")
	}
}

// A Static address that Azure reserves is refused, and the NIC is not stored.
func TestSDKNICStaticAddressReserved(t *testing.T) {
	ts := newParityServer(t)
	ctx := context.Background()
	nics, _ := armnetwork.NewInterfacesClient("sub-1", sdkconfig.AzureCredential(), clientOpts(ts))

	parityVNetWithSubnet(t, ts)

	body := parityNICBody(nil)
	props := body.Properties.IPConfigurations[0].Properties
	props.PrivateIPAllocationMethod = to.Ptr(armnetwork.IPAllocationMethodStatic)
	props.PrivateIPAddress = to.Ptr("10.0.1.1")

	if _, err := nics.BeginCreateOrUpdate(ctx, "rg-1", "nic1", body, nil); err == nil || respStatus(t, err) != 400 {
		t.Fatalf("create with a reserved address: want 400, got %v", err)
	}

	if _, err := nics.Get(ctx, "rg-1", "nic1", nil); err == nil || respStatus(t, err) != 404 {
		t.Fatalf("get after the refusal: want 404, got %v", err)
	}
}

// A load balancer whose backend pool a NIC still references cannot be deleted.
func TestSDKDeleteLoadBalancerInUseByNIC(t *testing.T) {
	ts := newParityServer(t)
	ctx := context.Background()
	nics, _ := armnetwork.NewInterfacesClient("sub-1", sdkconfig.AzureCredential(), clientOpts(ts))
	lbs, _ := armnetwork.NewLoadBalancersClient("sub-1", sdkconfig.AzureCredential(), clientOpts(ts))

	parityVNetWithSubnet(t, ts)

	lp, err := lbs.BeginCreateOrUpdate(ctx, "rg-1", "lb1", armnetwork.LoadBalancer{
		Location: to.Ptr("eastus"),
		SKU:      &armnetwork.LoadBalancerSKU{Name: to.Ptr(armnetwork.LoadBalancerSKUNameStandard)},
		Properties: &armnetwork.LoadBalancerPropertiesFormat{
			BackendAddressPools: []*armnetwork.BackendAddressPool{{Name: to.Ptr("pool1")}},
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	pollDone(t, lp)

	putNIC := func(pools []*armnetwork.BackendAddressPool) {
		np, perr := nics.BeginCreateOrUpdate(ctx, "rg-1", "nic1", parityNICBody(pools), nil)
		if perr != nil {
			t.Fatal(perr)
		}

		pollDone(t, np)
	}

	putNIC([]*armnetwork.BackendAddressPool{{ID: to.Ptr(parityBase + "loadBalancers/lb1/backendAddressPools/pool1")}})

	_, err = lbs.BeginDelete(ctx, "rg-1", "lb1", nil)
	if err == nil || respStatus(t, err) != 400 || errCode(t, err) != "InUseLoadBalancerCannotBeDeleted" {
		t.Fatalf("delete LB in use: want 400 InUseLoadBalancerCannotBeDeleted, got %v", err)
	}

	putNIC(nil)

	dp, err := lbs.BeginDelete(ctx, "rg-1", "lb1", nil)
	if err != nil {
		t.Fatalf("delete LB after disassociation: %v", err)
	}

	pollDone(t, dp)
}
