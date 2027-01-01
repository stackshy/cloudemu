package azure

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/privatedns/armprivatedns/v2"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/compat"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// TestAzurePrivateDNSCompat drives a Private DNS zone lifecycle through the
// real azure-sdk-for-go armprivatedns clients against the in-process wire
// server. Regression coverage: deleting a zone that still has a virtual
// network link must surface to SDK callers as HTTP 409 with error code
// CannotDeleteResource (not a generic failure), must leave the zone, link
// and records untouched, and must succeed once the link is removed.
func TestAzurePrivateDNSCompat(t *testing.T) {
	provider := cloudemu.NewAzure()
	sess := compat.BootAzureTLS(t, azureserver.Drivers{
		PrivateDNS: provider.PrivateDNS,
		Network:    provider.VNet,
	})
	sess.EnsureResourceGroup("sub-1", "rg-1")

	const (
		testSub = "sub-1"
		testRG  = "rg-1"

		zoneName = "example.internal"
		linkName = "link-1"
		recName  = "www"
		recIP    = "10.0.0.1"
		ttl      = int64(300)
	)

	vnetID := "/subscriptions/" + testSub + "/resourceGroups/" + testRG +
		"/providers/Microsoft.Network/virtualNetworks/vnet-1"

	myCloud := cloud.Configuration{
		ActiveDirectoryAuthorityHost: "https://login.microsoftonline.com/",
		Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
			cloud.ResourceManager: {
				Endpoint: sess.Endpoint(),
				Audience: "https://management.azure.com",
			},
		},
	}

	opts := &arm.ClientOptions{
		ClientOptions: azcore.ClientOptions{
			Cloud:     myCloud,
			Transport: sess.Transport(),
			Retry:     policy.RetryOptions{MaxRetries: -1},
		},
	}

	factory, err := armprivatedns.NewClientFactory(testSub, sdkconfig.AzureCredential(), opts)
	if err != nil {
		t.Fatalf("armprivatedns.NewClientFactory: %v", err)
	}

	zones := factory.NewPrivateZonesClient()
	links := factory.NewVirtualNetworkLinksClient()
	records := factory.NewRecordSetsClient()

	ctx := context.Background()

	pollOpts := &runtime.PollUntilDoneOptions{Frequency: time.Millisecond}

	// The link target must exist: create the VNet through the real SDK too.
	vnets, err := armnetwork.NewVirtualNetworksClient(testSub, sdkconfig.AzureCredential(), opts)
	if err != nil {
		t.Fatalf("armnetwork.NewVirtualNetworksClient: %v", err)
	}

	poller, err := vnets.BeginCreateOrUpdate(ctx, testRG, "vnet-1", armnetwork.VirtualNetwork{
		Location: to.Ptr("eastus"),
		Properties: &armnetwork.VirtualNetworkPropertiesFormat{
			AddressSpace: &armnetwork.AddressSpace{AddressPrefixes: []*string{to.Ptr("10.0.0.0/16")}},
		},
	}, nil)
	if err != nil {
		t.Fatalf("BeginCreateOrUpdate vnet: %v", err)
	}

	if _, err := poller.PollUntilDone(ctx, pollOpts); err != nil {
		t.Fatalf("create vnet: %v", err)
	}

	const svc = "privatedns"

	sess.Op(svc, "CreateOrUpdatePrivateZone", func() error {
		poller, err := zones.BeginCreateOrUpdate(ctx, testRG, zoneName, armprivatedns.PrivateZone{
			Location: to.Ptr("global"),
		}, nil)
		if err != nil {
			return err
		}

		created, err := poller.PollUntilDone(ctx, pollOpts)
		if err != nil {
			return err
		}

		if created.Name == nil || *created.Name != zoneName {
			return fmt.Errorf("zone name = %v, want %q", created.Name, zoneName)
		}

		return nil
	})

	sess.Op(svc, "CreateOrUpdateVirtualNetworkLink", func() error {
		poller, err := links.BeginCreateOrUpdate(ctx, testRG, zoneName, linkName, armprivatedns.VirtualNetworkLink{
			Location: to.Ptr("global"),
			Properties: &armprivatedns.VirtualNetworkLinkProperties{
				VirtualNetwork: &armprivatedns.SubResource{ID: to.Ptr(vnetID)},
			},
		}, nil)
		if err != nil {
			return err
		}

		if _, err := poller.PollUntilDone(ctx, pollOpts); err != nil {
			return err
		}

		return nil
	})

	sess.Op(svc, "CreateOrUpdateRecordSet", func() error {
		set, err := records.CreateOrUpdate(ctx, testRG, zoneName, armprivatedns.RecordTypeA, recName, armprivatedns.RecordSet{
			Properties: &armprivatedns.RecordSetProperties{
				TTL:      to.Ptr(ttl),
				ARecords: []*armprivatedns.ARecord{{IPv4Address: to.Ptr(recIP)}},
			},
		}, nil)
		if err != nil {
			return err
		}

		if set.Name == nil || *set.Name != recName {
			return fmt.Errorf("record name = %v, want %q", set.Name, recName)
		}

		return nil
	})

	// The refused delete: the SDK must surface HTTP 409 CannotDeleteResource.
	// This call is expected to fail, so it cannot go through sess.Op (which
	// records a failure as a red compat cell); assert the error directly.
	func() {
		poller, err := zones.BeginDelete(ctx, testRG, zoneName, nil)
		if err == nil {
			_, err = poller.PollUntilDone(ctx, pollOpts)
		}

		if err == nil {
			t.Fatal("delete zone with link succeeded, want 409 CannotDeleteResource")
		}

		var respErr *azcore.ResponseError
		if !errors.As(err, &respErr) {
			t.Fatalf("delete zone with link error = %T %v, want *azcore.ResponseError", err, err)
		}

		if respErr.StatusCode != 409 {
			t.Errorf("delete zone with link status = %d, want 409", respErr.StatusCode)
		}

		if code := respErr.ErrorCode; code != "CannotDeleteResource" {
			t.Errorf("delete zone with link error code = %q, want CannotDeleteResource", code)
		}
	}()

	// Everything must still be there, contents included.
	sess.Op(svc, "GetPrivateZone", func() error {
		got, err := zones.Get(ctx, testRG, zoneName, nil)
		if err != nil {
			return err
		}

		props := got.Properties
		if props == nil || props.NumberOfVirtualNetworkLinks == nil || *props.NumberOfVirtualNetworkLinks != 1 {
			return fmt.Errorf("zone links after refused delete = %+v, want 1", props)
		}

		if props.NumberOfRecordSets == nil || *props.NumberOfRecordSets != 2 {
			return fmt.Errorf("zone record sets after refused delete = %d, want 2 (SOA + A)", *props.NumberOfRecordSets)
		}

		return nil
	})

	sess.Op(svc, "GetVirtualNetworkLink", func() error {
		got, err := links.Get(ctx, testRG, zoneName, linkName, nil)
		if err != nil {
			return err
		}

		if got.Properties == nil || got.Properties.VirtualNetwork == nil ||
			got.Properties.VirtualNetwork.ID == nil || *got.Properties.VirtualNetwork.ID != vnetID {
			return fmt.Errorf("link after refused delete = %+v, want virtualNetwork.id %q", got.Properties, vnetID)
		}

		return nil
	})

	sess.Op(svc, "GetRecordSet", func() error {
		got, err := records.Get(ctx, testRG, zoneName, armprivatedns.RecordTypeA, recName, nil)
		if err != nil {
			return err
		}

		props := got.Properties
		if props == nil || props.TTL == nil || *props.TTL != ttl {
			return fmt.Errorf("record ttl after refused delete = %+v, want %d", props, ttl)
		}

		if len(props.ARecords) != 1 || props.ARecords[0].IPv4Address == nil || *props.ARecords[0].IPv4Address != recIP {
			return fmt.Errorf("record aRecords after refused delete = %+v, want [%s]", props.ARecords, recIP)
		}

		return nil
	})

	sess.Op(svc, "DeleteVirtualNetworkLink", func() error {
		poller, err := links.BeginDelete(ctx, testRG, zoneName, linkName, nil)
		if err != nil {
			return err
		}

		_, err = poller.PollUntilDone(ctx, pollOpts)

		return err
	})

	sess.Op(svc, "DeletePrivateZone", func() error {
		poller, err := zones.BeginDelete(ctx, testRG, zoneName, nil)
		if err != nil {
			return err
		}

		_, err = poller.PollUntilDone(ctx, pollOpts)

		return err
	})

	// The zone (and with it the record) is gone now: the SDK must surface a
	// 404 ResponseError, not some other failure (or none).
	_, err = zones.Get(ctx, testRG, zoneName, nil)
	if err == nil {
		t.Fatal("GET deleted zone succeeded, want 404")
	}

	var respErr *azcore.ResponseError

	if !errors.As(err, &respErr) {
		t.Fatalf("GET deleted zone error = %T %v, want *azcore.ResponseError with status 404", err, err)
	}

	if respErr.StatusCode != 404 {
		t.Errorf("GET deleted zone status = %d, want 404 (err %v)", respErr.StatusCode, err)
	}
}

// TestAzurePrivateDNSVNetDeleteCascadeCompat drives the vnet-delete cascade
// through the real SDKs: deleting a virtual network removes the private DNS
// links that point at it (as Azure does) — including a link whose target is
// an ARM id from another subscription — so the zone count drops, the
// deleted link reads back 404, a link to a still-live vnet survives (and
// keeps refusing the zone delete), and the zone deletes once that vnet is
// gone too.
func TestAzurePrivateDNSVNetDeleteCascadeCompat(t *testing.T) {
	provider := cloudemu.NewAzure()
	sess := compat.BootAzureTLS(t, azureserver.Drivers{
		PrivateDNS: provider.PrivateDNS,
		Network:    provider.VNet,
	})
	sess.EnsureResourceGroup("sub-1", "rg-1")

	const (
		testSub = "sub-1"
		testRG  = "rg-1"

		zoneName = "example.internal"
		link1    = "link-1"
		link2    = "link-2"
	)

	vnetID := func(name string) string {
		return "/subscriptions/" + testSub + "/resourceGroups/" + testRG +
			"/providers/Microsoft.Network/virtualNetworks/" + name
	}

	myCloud := cloud.Configuration{
		ActiveDirectoryAuthorityHost: "https://login.microsoftonline.com/",
		Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
			cloud.ResourceManager: {
				Endpoint: sess.Endpoint(),
				Audience: "https://management.azure.com",
			},
		},
	}

	opts := &arm.ClientOptions{
		ClientOptions: azcore.ClientOptions{
			Cloud:     myCloud,
			Transport: sess.Transport(),
			Retry:     policy.RetryOptions{MaxRetries: -1},
		},
	}

	factory, err := armprivatedns.NewClientFactory(testSub, sdkconfig.AzureCredential(), opts)
	if err != nil {
		t.Fatalf("armprivatedns.NewClientFactory: %v", err)
	}

	zones := factory.NewPrivateZonesClient()
	links := factory.NewVirtualNetworkLinksClient()

	ctx := context.Background()

	pollOpts := &runtime.PollUntilDoneOptions{Frequency: time.Millisecond}

	vnets, err := armnetwork.NewVirtualNetworksClient(testSub, sdkconfig.AzureCredential(), opts)
	if err != nil {
		t.Fatalf("armnetwork.NewVirtualNetworksClient: %v", err)
	}

	createVNet := func(name string) {
		t.Helper()

		poller, err := vnets.BeginCreateOrUpdate(ctx, testRG, name, armnetwork.VirtualNetwork{
			Location: to.Ptr("eastus"),
			Properties: &armnetwork.VirtualNetworkPropertiesFormat{
				AddressSpace: &armnetwork.AddressSpace{AddressPrefixes: []*string{to.Ptr("10.0.0.0/16")}},
			},
		}, nil)
		if err != nil {
			t.Fatalf("BeginCreateOrUpdate vnet %s: %v", name, err)
		}

		if _, err := poller.PollUntilDone(ctx, pollOpts); err != nil {
			t.Fatalf("create vnet %s: %v", name, err)
		}
	}

	createVNet("vnet-1")
	createVNet("vnet-2")

	const svc = "privatedns"

	sess.Op(svc, "CreateOrUpdatePrivateZone", func() error {
		poller, err := zones.BeginCreateOrUpdate(ctx, testRG, zoneName, armprivatedns.PrivateZone{
			Location: to.Ptr("global"),
		}, nil)
		if err != nil {
			return err
		}

		_, err = poller.PollUntilDone(ctx, pollOpts)

		return err
	})

	createLink := func(name, id string) {
		t.Helper()

		sess.Op(svc, "CreateOrUpdateVirtualNetworkLink", func() error {
			poller, err := links.BeginCreateOrUpdate(ctx, testRG, zoneName, name, armprivatedns.VirtualNetworkLink{
				Location: to.Ptr("global"),
				Properties: &armprivatedns.VirtualNetworkLinkProperties{
					VirtualNetwork: &armprivatedns.SubResource{ID: to.Ptr(id)},
				},
			}, nil)
			if err != nil {
				return err
			}

			_, err = poller.PollUntilDone(ctx, pollOpts)

			return err
		})
	}

	// link-1 targets vnet-1 through an ARM id from another subscription:
	// deleting vnet-1 under testSub must still sweep it, the way Azure
	// resolves the link by resource group and name alone.
	foreignVNet1 := "/subscriptions/other-sub/resourceGroups/" + testRG +
		"/providers/Microsoft.Network/virtualNetworks/vnet-1"

	createLink(link1, foreignVNet1)
	createLink(link2, vnetID("vnet-2"))

	deleteVNet := func(name string) {
		t.Helper()

		sess.Op("networking", "DeleteVPC", func() error {
			poller, err := vnets.BeginDelete(ctx, testRG, name, nil)
			if err != nil {
				return err
			}

			_, err = poller.PollUntilDone(ctx, pollOpts)

			return err
		})
	}

	// requireLinkGone asserts the SDK surfaces a 404 ResponseError for a
	// link the cascade removed (expected failures stay out of sess.Op).
	requireLinkGone := func(name string) {
		t.Helper()

		_, err := links.Get(ctx, testRG, zoneName, name, nil)
		if err == nil {
			t.Fatalf("GET link %s after its vnet was deleted succeeded, want 404", name)
		}

		var respErr *azcore.ResponseError
		if !errors.As(err, &respErr) {
			t.Fatalf("GET deleted link %s error = %T %v, want *azcore.ResponseError with status 404", name, err, err)
		}

		if respErr.StatusCode != 404 {
			t.Errorf("GET deleted link %s status = %d, want 404 (err %v)", name, respErr.StatusCode, err)
		}
	}

	// Deleting vnet-1 through the SDK removes link-1 with it.
	deleteVNet("vnet-1")
	requireLinkGone(link1)

	sess.Op(svc, "GetPrivateZone", func() error {
		got, err := zones.Get(ctx, testRG, zoneName, nil)
		if err != nil {
			return err
		}

		props := got.Properties
		if props == nil || props.NumberOfVirtualNetworkLinks == nil || *props.NumberOfVirtualNetworkLinks != 1 {
			return fmt.Errorf("zone links after vnet-1 delete = %+v, want 1", props)
		}

		return nil
	})

	// The link to the still-live vnet-2 survives untouched.
	sess.Op(svc, "GetVirtualNetworkLink", func() error {
		got, err := links.Get(ctx, testRG, zoneName, link2, nil)
		if err != nil {
			return err
		}

		if got.Properties == nil || got.Properties.VirtualNetwork == nil ||
			got.Properties.VirtualNetwork.ID == nil || *got.Properties.VirtualNetwork.ID != vnetID("vnet-2") {
			return fmt.Errorf("surviving link = %+v, want virtualNetwork.id %q", got.Properties, vnetID("vnet-2"))
		}

		return nil
	})

	// And it still refuses the zone delete with 409 CannotDeleteResource.
	func() {
		poller, err := zones.BeginDelete(ctx, testRG, zoneName, nil)
		if err == nil {
			_, err = poller.PollUntilDone(ctx, pollOpts)
		}

		if err == nil {
			t.Fatal("delete zone with surviving link succeeded, want 409 CannotDeleteResource")
		}

		var respErr *azcore.ResponseError
		if !errors.As(err, &respErr) {
			t.Fatalf("delete zone error = %T %v, want *azcore.ResponseError", err, err)
		}

		if respErr.StatusCode != 409 || respErr.ErrorCode != "CannotDeleteResource" {
			t.Errorf("delete zone = status %d code %q, want 409 CannotDeleteResource",
				respErr.StatusCode, respErr.ErrorCode)
		}
	}()

	// Deleting vnet-2 removes the last link; the zone delete now succeeds.
	deleteVNet("vnet-2")
	requireLinkGone(link2)

	sess.Op(svc, "DeletePrivateZone", func() error {
		poller, err := zones.BeginDelete(ctx, testRG, zoneName, nil)
		if err != nil {
			return err
		}

		_, err = poller.PollUntilDone(ctx, pollOpts)

		return err
	})
}
