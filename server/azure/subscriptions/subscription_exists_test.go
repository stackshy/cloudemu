package subscriptions_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// TestUnknownSubscriptionRejected: ARM answers 404 SubscriptionNotFound to a
// resource group create in a subscription that does not exist.
func TestUnknownSubscriptionRejected(t *testing.T) {
	ts := httptest.NewTLSServer(azureserver.NewFromProvider(cloudemu.NewAzure()))
	t.Cleanup(ts.Close)

	groups, err := armresources.NewResourceGroupsClient("dddddddd-0000-0000-0000-000000000004",
		sdkconfig.AzureCredential(), sdkconfig.AzureClientOptions(ts.URL, ts.Client()))
	if err != nil {
		t.Fatal(err)
	}

	gap := &servetest.Gap{Issues: []string{"D3"}, Symptom: "201"}

	servetest.Expect(t, gap, "resource group in an unknown subscription", func() error {
		var raw *http.Response

		_, err := groups.CreateOrUpdate(policy.WithCaptureResponse(t.Context(), &raw), "rg",
			armresources.ResourceGroup{Location: to.Ptr("eastus")}, nil)
		if err == nil {
			return fmt.Errorf("answered %d", raw.StatusCode)
		}

		var re *azcore.ResponseError
		if !errors.As(err, &re) || re.StatusCode != http.StatusNotFound || re.ErrorCode != "SubscriptionNotFound" {
			return fmt.Errorf("got %w, want 404 SubscriptionNotFound", err)
		}

		return nil
	})
}
