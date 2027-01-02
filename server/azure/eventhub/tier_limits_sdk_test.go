package eventhub_test

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/eventhub/armeventhub"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

func TestSDKBasicTierLimits(t *testing.T) {
	ts := newServer(t)
	ctx := context.Background()
	cred := sdkconfig.AzureCredential()

	ns, err := armeventhub.NewNamespacesClient(subID, cred, clientOpts(ts))
	if err != nil {
		t.Fatal(err)
	}

	hubs, err := armeventhub.NewEventHubsClient(subID, cred, clientOpts(ts))
	if err != nil {
		t.Fatal(err)
	}

	groups, err := armeventhub.NewConsumerGroupsClient(subID, cred, clientOpts(ts))
	if err != nil {
		t.Fatal(err)
	}

	basic := armeventhub.EHNamespace{
		Location: to.Ptr("eastus"),
		SKU:      &armeventhub.SKU{Name: to.Ptr(armeventhub.SKUNameBasic)},
	}

	poller, err := ns.BeginCreateOrUpdate(ctx, rgName, nsName, basic, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := poller.PollUntilDone(ctx, nil); err != nil {
		t.Fatal(err)
	}

	for i := 1; i <= 10; i++ {
		_, err = hubs.CreateOrUpdate(ctx, rgName, nsName, "h"+strconv.Itoa(i), armeventhub.Eventhub{}, nil)
		if err != nil {
			t.Fatalf("create hub %d: %v", i, err)
		}
	}

	checkBadRequest := func(what string, err error) {
		t.Helper()

		var respErr *azcore.ResponseError
		if !errors.As(err, &respErr) || respErr.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: got %v, want HTTP 400", what, err)
		}
	}

	_, err = hubs.CreateOrUpdate(ctx, rgName, nsName, "h11", armeventhub.Eventhub{}, nil)
	checkBadRequest("eleventh hub", err)

	_, err = groups.CreateOrUpdate(ctx, rgName, nsName, "h1", "g2", armeventhub.ConsumerGroup{}, nil)
	checkBadRequest("second consumer group", err)

	basic.Properties = &armeventhub.EHNamespaceProperties{
		IsAutoInflateEnabled: to.Ptr(true), MaximumThroughputUnits: to.Ptr[int32](100),
	}
	_, err = ns.BeginCreateOrUpdate(ctx, rgName, nsName, basic, nil)
	checkBadRequest("Basic auto-inflate", err)
}
