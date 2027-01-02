package eventhub_test

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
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

	checkBadRequest := func(message string, err error) {
		t.Helper()

		var respErr *azcore.ResponseError
		if !errors.As(err, &respErr) || respErr.StatusCode != http.StatusBadRequest ||
			respErr.ErrorCode != "BadRequest" || !strings.Contains(respErr.Error(), message) {
			t.Errorf("got %v, want HTTP 400 BadRequest containing %q", err, message)
		}
	}

	_, err = hubs.CreateOrUpdate(ctx, rgName, nsName, "h11", armeventhub.Eventhub{}, nil)
	checkBadRequest("at most 10 event hubs", err)

	_, err = groups.CreateOrUpdate(ctx, rgName, nsName, "h1", "g2", armeventhub.ConsumerGroup{}, nil)
	checkBadRequest("only one consumer group", err)

	basic.Properties = &armeventhub.EHNamespaceProperties{
		IsAutoInflateEnabled: to.Ptr(true), MaximumThroughputUnits: to.Ptr[int32](10),
	}
	_, err = ns.BeginCreateOrUpdate(ctx, rgName, nsName, basic, nil)
	checkBadRequest("Auto-inflate is supported only on the Standard tier", err)

	standard := armeventhub.EHNamespace{
		Location: to.Ptr("eastus"),
		SKU:      &armeventhub.SKU{Name: to.Ptr(armeventhub.SKUNameStandard)},
		Properties: &armeventhub.EHNamespaceProperties{
			IsAutoInflateEnabled: to.Ptr(true), MaximumThroughputUnits: to.Ptr[int32](41),
		},
	}

	_, err = ns.BeginCreateOrUpdate(ctx, rgName, nsName, standard, nil)
	checkBadRequest("maximumThroughputUnits must be between 0 and 40", err)
}
