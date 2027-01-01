package vnet_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

// Real ARM rejects a virtual network whose addressSpace holds a prefix that is
// not valid CIDR notation: 400 InvalidCIDRNotation, and nothing is stored.

func putVNetPrefixes(ctx context.Context, vnets *armnetwork.VirtualNetworksClient, name string, prefixes ...string) error {
	ptrs := make([]*string, len(prefixes))
	for i := range prefixes {
		ptrs[i] = to.Ptr(prefixes[i])
	}

	_, err := vnets.BeginCreateOrUpdate(ctx, "rg-1", name, armnetwork.VirtualNetwork{
		Location: to.Ptr("eastus"),
		Properties: &armnetwork.VirtualNetworkPropertiesFormat{
			AddressSpace: &armnetwork.AddressSpace{AddressPrefixes: ptrs},
		},
	}, nil)

	return err
}

func TestSDKVNetInvalidAddressPrefixRejected(t *testing.T) {
	ts := newVNetServer(t)
	ctx := context.Background()

	vnets, _ := armnetwork.NewVirtualNetworksClient("sub-1", sdkconfig.AzureCredential(), clientOpts(ts))

	for _, bad := range []string{"bogus", "10.0.0.0", "10.0.0.0/33", "10.0.0.1/16", "10.0.0.0/", ""} {
		err := putVNetPrefixes(ctx, vnets, "vnet-bad", bad)
		if err == nil {
			t.Fatalf("prefix %q: want error, got nil", bad)
		}

		if got := respStatus(t, err); got != 400 {
			t.Fatalf("prefix %q: status = %d, want 400", bad, got)
		}

		var respErr *azcore.ResponseError
		if !errors.As(err, &respErr) || respErr.ErrorCode != "InvalidCIDRNotation" {
			t.Fatalf("prefix %q: error = %v, want code InvalidCIDRNotation", bad, err)
		}

		if !strings.Contains(respErr.Error(), bad) {
			t.Fatalf("prefix %q: message should name the bad prefix: %v", bad, err)
		}
	}

	// A prefix with host bits set names the canonical network in the message.
	err := putVNetPrefixes(ctx, vnets, "vnet-bad", "10.0.0.1/16")
	if err == nil || !strings.Contains(err.Error(), "should be 10.0.0.0/16") {
		t.Fatalf("host-bits prefix: want canonical network 10.0.0.0/16 in message, got %v", err)
	}

	if _, err := vnets.Get(ctx, "rg-1", "vnet-bad", nil); err == nil {
		t.Fatal("rejected vnet must not be stored")
	}
}

// One bad prefix among valid ones still rejects the whole request.
func TestSDKVNetMixedAddressPrefixesRejected(t *testing.T) {
	ts := newVNetServer(t)
	ctx := context.Background()

	vnets, _ := armnetwork.NewVirtualNetworksClient("sub-1", sdkconfig.AzureCredential(), clientOpts(ts))

	err := putVNetPrefixes(ctx, vnets, "vnet-mixed", "10.0.0.0/16", "not-a-cidr")
	if err == nil {
		t.Fatal("want error, got nil")
	}

	if got := respStatus(t, err); got != 400 {
		t.Fatalf("status = %d, want 400", got)
	}
}

func TestSDKVNetValidAddressPrefixesAccepted(t *testing.T) {
	ts := newVNetServer(t)
	ctx := context.Background()

	vnets, _ := armnetwork.NewVirtualNetworksClient("sub-1", sdkconfig.AzureCredential(), clientOpts(ts))

	p, err := vnets.BeginCreateOrUpdate(ctx, "rg-1", "vnet-ok", armnetwork.VirtualNetwork{
		Location: to.Ptr("eastus"),
		Properties: &armnetwork.VirtualNetworkPropertiesFormat{
			AddressSpace: &armnetwork.AddressSpace{AddressPrefixes: []*string{
				to.Ptr("10.0.0.0/16"), to.Ptr("fd00::/48"),
			}},
		},
	}, nil)
	if err != nil {
		t.Fatalf("valid IPv4+IPv6 prefixes: %v", err)
	}

	pollDone(t, p)
}

// Azure refuses the multicast, broadcast, loopback, link-local and internal DNS
// ranges in an address space, and prefixes that overlap each other.
func TestSDKVNetReservedOrOverlappingPrefixesRejected(t *testing.T) {
	ts := newVNetServer(t)
	ctx := context.Background()

	vnets, _ := armnetwork.NewVirtualNetworksClient("sub-1", sdkconfig.AzureCredential(), clientOpts(ts))

	for _, bad := range [][]string{
		{"224.0.0.0/4"},
		{"224.0.0.0/8"},
		{"255.255.255.255/32"},
		{"127.0.0.0/8"},
		{"169.254.0.0/16"},
		{"168.63.129.16/32"},
		{"10.0.0.0/16", "127.0.0.0/8"},
		{"10.1.0.0/16", "10.1.1.0/24"},
		{"10.1.1.0/24", "10.1.0.0/16"},
		{"10.1.0.0/16", "10.2.0.0/16", "10.1.0.0/16"},
		{"fd00::/48", "fd00::/64"},
	} {
		err := putVNetPrefixes(ctx, vnets, "vnet-bad", bad...)
		if err == nil {
			t.Fatalf("prefixes %v: want error, got nil", bad)
		}

		if got := respStatus(t, err); got != 400 {
			t.Fatalf("prefixes %v: status = %d, want 400", bad, got)
		}

		if !strings.Contains(err.Error(), bad[len(bad)-1]) {
			t.Fatalf("prefixes %v: message should name the bad prefix: %v", bad, err)
		}
	}

	if _, err := vnets.Get(ctx, "rg-1", "vnet-bad", nil); err == nil {
		t.Fatal("rejected vnet must not be stored")
	}

	if err := putVNetPrefixes(ctx, vnets, "vnet-ok", "10.1.0.0/16", "10.2.0.0/16", "100.64.0.0/10", "169.253.0.0/16"); err != nil {
		t.Fatalf("adjacent, separate prefixes: %v", err)
	}
}
