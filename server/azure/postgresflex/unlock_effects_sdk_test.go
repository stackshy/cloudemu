package postgresflex_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/postgresql/armpostgresqlflexibleservers"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// TestUnlockEffectsSDK checks that the metrics of a create are there when the
// create is done.
func TestUnlockEffectsSDK(t *testing.T) {
	cloudP := cloudemu.NewAzure()
	ts := httptest.NewTLSServer(azureserver.New(azureserver.Drivers{PostgresFlex: cloudP.PostgresFlex}))
	t.Cleanup(ts.Close)
	ensureRG(t, ts, "sub-1", "rg-1")

	opts := &arm.ClientOptions{ClientOptions: azcore.ClientOptions{
		Transport: ts.Client(),
		Cloud: cloud.Configuration{Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
			cloud.ResourceManager: {Endpoint: ts.URL, Audience: "https://management.azure.com"},
		}},
	}}
	ctx := context.Background()

	client, err := armpostgresqlflexibleservers.NewServersClient("sub-1", sdkconfig.AzureCredential(), opts)
	require.NoError(t, err)

	poller, err := client.BeginCreate(ctx, "rg-1", "srv1", armpostgresqlflexibleservers.Server{
		Location: to.Ptr("eastus"),
		Properties: &armpostgresqlflexibleservers.ServerProperties{
			AdministratorLogin:         to.Ptr("pgadm"),
			AdministratorLoginPassword: to.Ptr("P@ssw0rd1234"),
		},
	}, nil)
	require.NoError(t, err)

	_, err = poller.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	metrics, err := cloudP.Monitor.ListMetrics(ctx, "Microsoft.DBforPostgreSQL/flexibleServers")
	require.NoError(t, err)
	require.Contains(t, metrics, "cpu_percent")
}
