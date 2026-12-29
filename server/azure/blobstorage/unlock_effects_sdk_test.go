package blobstorage_test

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// TestUnlockEffectsSDK checks that the metrics of an upload are there when the
// reply is.
func TestUnlockEffectsSDK(t *testing.T) {
	cloud := cloudemu.NewAzure()
	ts := httptest.NewServer(azureserver.New(azureserver.Drivers{BlobStorage: cloud.BlobStorage}))
	t.Cleanup(ts.Close)

	client, err := azblob.NewClientWithNoCredential(ts.URL+"/", &azblob.ClientOptions{
		ClientOptions: policy.ClientOptions{Transport: ts.Client(), Retry: policy.RetryOptions{MaxRetries: -1}},
	})
	require.NoError(t, err)

	ctx := context.Background()
	_, err = client.CreateContainer(ctx, "ctr1", nil)
	require.NoError(t, err)

	_, err = client.UploadBuffer(ctx, "ctr1", "k", []byte("x"), nil)
	require.NoError(t, err)

	now := time.Now()
	got, err := cloud.Monitor.GetMetricData(ctx, mondriver.GetMetricInput{
		Namespace: "Microsoft.Storage/storageAccounts", MetricName: "Transactions", Dimensions: map[string]string{"containerName": "ctr1"},
		StartTime: now.Add(-time.Hour), EndTime: now.Add(time.Hour), Period: 60, Stat: "Sum",
	})
	require.NoError(t, err)
	require.NotEmpty(t, got.Values)
}
