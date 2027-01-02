package signalr_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/signalr/armsignalr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

func newSDKClient(t *testing.T, srv *httptest.Server) *armsignalr.Client {
	t.Helper()

	client, err := armsignalr.NewClient("sub1", sdkconfig.AzureCredential(), &arm.ClientOptions{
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

	return client
}

// TestSDKRestart drives the restart action with the real SDK: its poller ends
// for an existing resource, and a missing one is a ResourceNotFound.
func TestSDKRestart(t *testing.T) {
	ctx := context.Background()
	client := newSDKClient(t, newServer(t))

	restart := func() error {
		poller, err := client.BeginRestart(ctx, "rg1", "sig1", nil)
		if err != nil {
			return err
		}

		_, err = poller.PollUntilDone(ctx, nil)

		return err
	}

	var respErr *azcore.ResponseError

	require.ErrorAs(t, restart(), &respErr)
	assert.Equal(t, http.StatusNotFound, respErr.StatusCode)
	assert.Equal(t, "ResourceNotFound", respErr.ErrorCode)

	create, err := client.BeginCreateOrUpdate(ctx, "rg1", "sig1", armsignalr.ResourceInfo{
		Location: to.Ptr("eastus"),
		SKU:      &armsignalr.ResourceSKU{Name: to.Ptr("Standard_S1"), Capacity: to.Ptr[int32](1)},
	}, nil)
	require.NoError(t, err)

	_, err = create.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	require.NoError(t, restart())
}

func TestSDKRejectsLocationChange(t *testing.T) {
	client := newSDKClient(t, newServer(t))
	ctx := context.Background()
	put := func(location string) error {
		poller, err := client.BeginCreateOrUpdate(ctx, "rg1", "sig1", armsignalr.ResourceInfo{
			Location: to.Ptr(location),
			SKU:      &armsignalr.ResourceSKU{Name: to.Ptr("Standard_S1"), Capacity: to.Ptr[int32](1)},
		}, nil)
		if err != nil {
			return err
		}

		_, err = poller.PollUntilDone(ctx, nil)

		return err
	}

	require.NoError(t, put("eastus"))

	var respErr *azcore.ResponseError

	require.ErrorAs(t, put("westus"), &respErr)
	assert.Equal(t, http.StatusConflict, respErr.StatusCode)
	assert.Equal(t, "InvalidResourceLocation", respErr.ErrorCode)

	got, err := client.Get(ctx, "rg1", "sig1", nil)
	require.NoError(t, err)
	assert.Equal(t, to.Ptr("eastus"), got.Location)
}
