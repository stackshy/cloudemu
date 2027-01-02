package redisenterprise_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/redisenterprise/armredisenterprise"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

func TestSDKClusterReplacementAndLocation(t *testing.T) {
	ctx := context.Background()
	srv := newServer(t)

	client, err := armredisenterprise.NewClient("sub1", sdkconfig.AzureCredential(), &arm.ClientOptions{
		ClientOptions: policy.ClientOptions{
			Cloud: cloud.Configuration{Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
				cloud.ResourceManager: {Endpoint: srv.URL, Audience: "https://management.azure.com"},
			}},
			InsecureAllowCredentialWithHTTP: true,
			Retry:                           policy.RetryOptions{MaxRetries: -1},
			Transport:                       srv.Client(),
		},
		DisableRPRegistration: true,
	})
	require.NoError(t, err)

	put := func(location string, tags map[string]*string) error {
		poller, err := client.BeginCreate(ctx, "rg1", "cache1", armredisenterprise.Cluster{
			Location: to.Ptr(location), Tags: tags,
			SKU: &armredisenterprise.SKU{Name: to.Ptr(armredisenterprise.SKUNameEnterpriseE10)},
		}, nil)
		if err != nil {
			return err
		}

		_, err = poller.PollUntilDone(ctx, nil)

		return err
	}

	require.NoError(t, put("westus", map[string]*string{"env": to.Ptr("dev")}))
	before, err := client.Get(ctx, "rg1", "cache1", nil)
	require.NoError(t, err)
	require.Equal(t, to.Ptr("dev"), before.Tags["env"])
	require.NoError(t, put("WestUS", nil))

	var respErr *azcore.ResponseError

	require.ErrorAs(t, put("eastus", map[string]*string{"env": to.Ptr("prod")}), &respErr)
	assert.Equal(t, http.StatusConflict, respErr.StatusCode)
	assert.Equal(t, "InvalidResourceLocation", respErr.ErrorCode)

	got, err := client.Get(ctx, "rg1", "cache1", nil)
	require.NoError(t, err)
	assert.Equal(t, to.Ptr("westus"), got.Location)
	assert.Empty(t, got.Tags)
}
