package aks_test

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/containerservice/armcontainerservice/v6"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// TestUnlockEffectsSDK checks that a created cluster reads back and its metrics
// are there when the create is done.
func TestUnlockEffectsSDK(t *testing.T) {
	cloud := cloudemu.NewAzure()
	ts := httptest.NewTLSServer(azureserver.New(azureserver.Drivers{AKS: cloud.AKS}))
	t.Cleanup(ts.Close)
	ensureRG(t, ts, "sub-1", "rg-1")

	ctx := context.Background()
	client := newAKSClusterClient(t, ts)

	poller, err := client.BeginCreateOrUpdate(ctx, "rg-1", "c1", armcontainerservice.ManagedCluster{Location: to.Ptr("eastus")}, nil)
	require.NoError(t, err)

	_, err = poller.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	cluster, err := client.Get(ctx, "rg-1", "c1", nil)
	require.NoError(t, err)

	now := time.Now()
	got, err := cloud.Monitor.GetMetricData(ctx, mondriver.GetMetricInput{
		Namespace: "Microsoft.ContainerService/managedClusters", MetricName: "node_count", Dimensions: map[string]string{"resourceId": *cluster.ID},
		StartTime: now.Add(-time.Hour), EndTime: now.Add(time.Hour), Period: 60, Stat: "Sum",
	})
	require.NoError(t, err)
	require.NotEmpty(t, got.Values)
}
