package applicationgateway_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// UpdateTags replaces the tags and keeps the gateway; delete then 404.
func TestSDKGatewayTagsAndDelete(t *testing.T) {
	client := newClient(t)
	ctx := context.Background()

	createGateway(t, client, fullGateway(2))

	got, err := client.UpdateTags(ctx, testRG, gwName, armnetwork.TagsObject{Tags: map[string]*string{"env": to.Ptr("test")}}, nil)
	if err != nil || *got.Tags["env"] != "test" || len(got.Properties.BackendAddressPools) == 0 {
		t.Fatalf("UpdateTags = %+v, %v", got.Tags, err)
	}

	if _, err := client.UpdateTags(ctx, testRG, "missing", armnetwork.TagsObject{}, nil); err == nil {
		t.Fatal("UpdateTags on a missing gateway succeeded")
	}

	p, err := client.BeginDelete(ctx, testRG, gwName, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := p.PollUntilDone(ctx, nil); err != nil {
		t.Fatal(err)
	}

	_, err = client.Get(ctx, testRG, gwName, nil)

	var re *azcore.ResponseError
	if !errors.As(err, &re) || re.StatusCode != http.StatusNotFound {
		t.Fatalf("get after delete: %v", err)
	}
}

// Child collections read back through the gateway's sub-resource paths.
func TestGatewayChildReads(t *testing.T) {
	cloudP := cloudemu.NewAzure()
	ts := httptest.NewTLSServer(azureserver.New(azureserver.Drivers{AppGateway: cloudP.AppGateway, Network: cloudP.VNet}))
	t.Cleanup(ts.Close)
	ensureRG(t, ts, testSub, testRG)

	client, err := armnetwork.NewApplicationGatewaysClient(testSub, sdkconfig.AzureCredential(), &arm.ClientOptions{ClientOptions: azcore.ClientOptions{
		Cloud: cloud.Configuration{Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
			cloud.ResourceManager: {Endpoint: ts.URL, Audience: "https://management.azure.com"},
		}},
		Transport: ts.Client(),
		Retry:     policy.RetryOptions{MaxRetries: -1},
	}})
	if err != nil {
		t.Fatal(err)
	}

	createGateway(t, client, fullGateway(2))

	checks := []struct {
		method, path string
		want         int
	}{
		{http.MethodGet, "/backendAddressPools", http.StatusOK},
		{http.MethodGet, "/backendAddressPools/pool1", http.StatusOK},
		{http.MethodGet, "/backendAddressPools/missing", http.StatusNotFound},
		{http.MethodGet, "/nonsense", http.StatusNotFound},
		{http.MethodDelete, "/backendAddressPools/pool1", http.StatusMethodNotAllowed},
	}

	for _, c := range checks {
		req, _ := http.NewRequestWithContext(context.Background(), c.method, ts.URL+gwID()+c.path+"?api-version=2024-05-01", nil)

		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}

		_ = resp.Body.Close()

		if resp.StatusCode != c.want {
			t.Errorf("%s %s = %d, want %d", c.method, c.path, resp.StatusCode, c.want)
		}
	}
}
