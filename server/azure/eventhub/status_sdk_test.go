package eventhub_test

import (
	"errors"
	"net/http"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/eventhub/armeventhub"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

func TestSDKEventHubStatus(t *testing.T) {
	ts := newServer(t)
	ctx := t.Context()
	credential := sdkconfig.AzureCredential()
	namespaces, err := armeventhub.NewNamespacesClient(subID, credential, clientOpts(ts))
	if err != nil {
		t.Fatal(err)
	}
	createNamespace(t, ctx, namespaces)
	hubs, err := armeventhub.NewEventHubsClient(subID, credential, clientOpts(ts))
	if err != nil {
		t.Fatal(err)
	}
	want := armeventhub.EntityStatus("SendDisabled")
	created, err := hubs.CreateOrUpdate(ctx, rgName, nsName, ehName, armeventhub.Eventhub{
		Properties: &armeventhub.Properties{Status: to.Ptr(want)},
	}, nil)
	if err != nil || created.Properties == nil || created.Properties.Status == nil || *created.Properties.Status != want {
		t.Fatalf("PUT returned properties %+v, error %v", created.Properties, err)
	}
	_, err = hubs.CreateOrUpdate(ctx, rgName, nsName, ehName, armeventhub.Eventhub{
		Properties: &armeventhub.Properties{Status: to.Ptr(armeventhub.EntityStatus("Bogus"))},
	}, nil)
	var responseError *azcore.ResponseError
	if !errors.As(err, &responseError) || responseError.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid status returned %v, want HTTP 400", err)
	}
	got, err := hubs.Get(ctx, rgName, nsName, ehName, nil)
	if err != nil || got.Properties == nil || got.Properties.Status == nil || *got.Properties.Status != want {
		t.Fatalf("GET returned properties %+v, error %v", got.Properties, err)
	}
}
