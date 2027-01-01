package azure_test

import (
	"context"
	"fmt"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// TestTagsAPIRecordsOneOperation: updating the tags of a virtual network
// through the Tags API is one operation of its own type in the Activity Log.
// The write the API sends to the network is not in it.
func TestTagsAPIRecordsOneOperation(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAzure(config.WithAzureSubscriptions("sub-tags-audit"))

	ts := httptest.NewTLSServer(azureserver.NewFromProvider(p))
	t.Cleanup(ts.Close)

	const sub, group = "sub-tags-audit", "rg-tags-audit"

	ensureRG(t, ts, sub, group)

	opts := sdkconfig.AzureClientOptions(ts.URL, ts.Client())

	vnets, err := armnetwork.NewVirtualNetworksClient(sub, sdkconfig.AzureCredential(), opts)
	if err != nil {
		t.Fatal(err)
	}

	poller, err := vnets.BeginCreateOrUpdate(ctx, group, "tagged", armnetwork.VirtualNetwork{
		Location: to.Ptr("eastus"),
		Properties: &armnetwork.VirtualNetworkPropertiesFormat{
			AddressSpace: &armnetwork.AddressSpace{AddressPrefixes: []*string{to.Ptr("10.0.0.0/16")}},
		},
	}, nil)
	if err != nil {
		t.Fatalf("create vnet: %v", err)
	}

	if _, err := poller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("create vnet: %v", err)
	}

	earlier, err := p.Monitor.ListActivityLogEvents(ctx, mondriver.ActivityLogQuery{})
	if err != nil {
		t.Fatal(err)
	}

	tags, err := armresources.NewTagsClient(sub, sdkconfig.AzureCredential(), opts)
	if err != nil {
		t.Fatal(err)
	}

	scope := "subscriptions/" + sub + "/resourceGroups/" + group + "/providers/Microsoft.Network/virtualNetworks/tagged"

	if _, err := tags.UpdateAtScope(ctx, scope, armresources.TagsPatchResource{
		Operation:  to.Ptr(armresources.TagsPatchOperationMerge),
		Properties: &armresources.Tags{Tags: map[string]*string{"env": to.Ptr("prod")}},
	}, nil); err != nil {
		t.Fatalf("update tags at scope: %v", err)
	}

	servetest.Expect(t, nil, "tags operation", func() error {
		events, err := p.Monitor.ListActivityLogEvents(ctx, mondriver.ActivityLogQuery{})
		if err != nil {
			return err
		}

		events = events[:len(events)-len(earlier)]

		var got []string
		for i := range events {
			got = append(got, events[i].OperationName+" "+events[i].Status)
		}

		const write = "Microsoft.Resources/tags/write "
		if want := []string{write + "Succeeded", write + "Started"}; !slices.Equal(got, want) {
			return fmt.Errorf("the update left the events %v, want %v", got, want)
		}

		if events[0].CorrelationID == "" || events[0].CorrelationID != events[1].CorrelationID {
			return fmt.Errorf("correlation ids %q and %q, want one", events[0].CorrelationID, events[1].CorrelationID)
		}

		return nil
	})
}
