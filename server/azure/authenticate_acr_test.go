package azure

import (
	"context"
	"net/http"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/containers/azcontainerregistry"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

// TestRegistryExchangeAudience: a registry exchanges an Entra token for the
// registry or the Resource Manager, and none for another service.
func TestRegistryExchangeAudience(t *testing.T) {
	e := newDataPlaneAuthEnv(t, true)
	e.arm(http.MethodPut, "/providers/Microsoft.ContainerRegistry/registries/exchangereg", "2023-07-01",
		`{"location":"eastus","sku":{"name":"Basic"}}`)

	list := func(audience string) error {
		opts := sdkconfig.AzureClientOptions(e.srv.URL, e.srv.Client()).ClientOptions
		opts.Cloud = cloud.Configuration{Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
			azcontainerregistry.ServiceName: {Audience: audience},
		}}

		c, err := azcontainerregistry.NewClient(e.srv.URL, sdkconfig.AzureTokenCredential(e.token(audience)),
			&azcontainerregistry.ClientOptions{ClientOptions: opts})
		if err != nil {
			t.Fatal(err)
		}

		_, err = c.NewListRepositoriesPager(nil).NextPage(context.Background())

		return err
	}

	for _, aud := range []string{"https://containerregistry.azure.net", armTokenAudience, "https://management.core.windows.net/"} {
		if err := list(aud); err != nil {
			t.Errorf("token for %s: %v", aud, err)
		}
	}

	for _, aud := range []string{vaultAudience, storageAudience, "https://eventgrid.azure.net"} {
		if got := sdkStatus(list(aud)); got != http.StatusUnauthorized {
			t.Errorf("token for %s: status = %d, want 401", aud, got)
		}
	}
}
