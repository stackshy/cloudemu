package vnet_test

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

const concurrentUpdates = 40

// TestConcurrentVirtualNetworkUpdateTags: concurrent armnetwork UpdateTags on
// one virtual network each replace the whole set, so the result is exactly one
// caller's set, and the network stays resolvable by its group and name.
func TestConcurrentVirtualNetworkUpdateTags(t *testing.T) {
	ts := newVNetServer(t)
	ctx := context.Background()

	client, err := armnetwork.NewVirtualNetworksClient("sub-1", sdkconfig.AzureCredential(), clientOpts(ts))
	if err != nil {
		t.Fatal(err)
	}

	cp, err := client.BeginCreateOrUpdate(ctx, "rg-1", "vnet-race", armnetwork.VirtualNetwork{
		Location: to.Ptr("westus2"),
		Properties: &armnetwork.VirtualNetworkPropertiesFormat{
			AddressSpace: &armnetwork.AddressSpace{AddressPrefixes: []*string{to.Ptr("10.0.0.0/16")}},
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	pollDone(t, cp)

	var wg sync.WaitGroup

	for i := range concurrentUpdates {
		wg.Go(func() {
			_, uerr := client.UpdateTags(ctx, "rg-1", "vnet-race", armnetwork.TagsObject{Tags: map[string]*string{
				"a": to.Ptr(fmt.Sprint(i)), "b": to.Ptr(fmt.Sprint(i)),
			}}, nil)
			if uerr != nil {
				t.Errorf("UpdateTags %d: %v", i, uerr)
			}
		})
	}

	wg.Wait()

	got, err := client.Get(ctx, "rg-1", "vnet-race", nil)
	if err != nil {
		t.Fatalf("Get after the updates: %v", err)
	}

	assertTagCount(t, got.Tags, 2)

	if *got.Tags["a"] != *got.Tags["b"] {
		t.Fatalf("tags mix two updates: %v %v", *got.Tags["a"], *got.Tags["b"])
	}
}

// TestUpdateTagsRacesDelete: an UpdateTags racing a delete of the same
// application security group never brings the group back.
func TestUpdateTagsRacesDelete(t *testing.T) {
	ts := newVNetServer(t)
	ctx := context.Background()

	client, err := armnetwork.NewApplicationSecurityGroupsClient("sub-1", sdkconfig.AzureCredential(), clientOpts(ts))
	if err != nil {
		t.Fatal(err)
	}

	for i := range concurrentUpdates {
		name := fmt.Sprintf("asg-race-%d", i)
		pollDone(t, mustBeginASG(t, ctx, client, "rg-1", name, armnetwork.ApplicationSecurityGroup{Location: to.Ptr("westus2")}))

		var wg sync.WaitGroup

		wg.Go(func() {
			_, _ = client.UpdateTags(ctx, "rg-1", name, armnetwork.TagsObject{Tags: map[string]*string{"k": to.Ptr("v")}}, nil)
		})
		wg.Go(func() {
			dp, derr := client.BeginDelete(ctx, "rg-1", name, nil)
			if derr != nil {
				t.Errorf("delete %s: %v", name, derr)
				return
			}

			if _, derr = dp.PollUntilDone(ctx, nil); derr != nil {
				t.Errorf("delete %s: %v", name, derr)
			}
		})
		wg.Wait()

		if _, gerr := client.Get(ctx, "rg-1", name, nil); gerr == nil {
			t.Fatalf("round %d: the deleted group came back after a racing UpdateTags", i)
		}
	}
}
