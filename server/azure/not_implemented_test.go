package azure_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// TestUnservedProviderNotImplemented lists the operations of a resource
// provider cloudemu does not serve, at tenant scope, through the SDK's ARM
// pipeline: it must read ARM's NotImplemented, not a storage error.
func TestUnservedProviderNotImplemented(t *testing.T) {
	ts := httptest.NewTLSServer(azureserver.NewFromProvider(cloudemu.NewAzure()))
	defer ts.Close()

	client, err := arm.NewClient("armresources", "v1.0.0", sdkconfig.AzureCredential(), &arm.ClientOptions{
		DisableRPRegistration: true,
		ClientOptions: azcore.ClientOptions{
			Transport: ts.Client(),
			Cloud: cloud.Configuration{Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
				cloud.ResourceManager: {Endpoint: ts.URL, Audience: "https://management.azure.com"},
			}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	servetest.Expect(t, nil, "unserved provider", func() error {
		req, err := runtime.NewRequest(t.Context(), http.MethodGet,
			runtime.JoinPaths(client.Endpoint(), "/providers/Microsoft.Quantum/operations?api-version=2025-12-15-preview"))
		if err != nil {
			return err
		}

		resp, err := client.Pipeline().Do(req)
		if err != nil {
			return err
		}

		defer resp.Body.Close()

		var rerr *azcore.ResponseError
		if !errors.As(runtime.NewResponseError(resp), &rerr) {
			return fmt.Errorf("status %d is no ResponseError", resp.StatusCode)
		}

		if rerr.StatusCode != http.StatusNotImplemented || rerr.ErrorCode != "NotImplemented" {
			return fmt.Errorf("GET operations: %d %s, want 501 NotImplemented", rerr.StatusCode, rerr.ErrorCode)
		}

		return nil
	})
}
