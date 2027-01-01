package acr_test

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/containers/azcontainerregistry"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
	crdriver "github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// TestUnlockEffectsSDK checks that a pushed image is listed and its metric is
// there when the push returns. No wire path pushes a manifest, so the push goes
// through the library.
func TestUnlockEffectsSDK(t *testing.T) {
	cloud := cloudemu.NewAzure()
	ts := httptest.NewTLSServer(azureserver.New(azureserver.Drivers{ACR: cloud.ACR}))
	t.Cleanup(ts.Close)

	client, err := azcontainerregistry.NewClient(ts.URL, sdkconfig.AzureCredential(), &azcontainerregistry.ClientOptions{
		ClientOptions: policy.ClientOptions{Transport: ts.Client(), Retry: policy.RetryOptions{MaxRetries: -1}},
	})
	require.NoError(t, err)

	ctx := context.Background()
	_, err = cloud.ACR.CreateRepository(ctx, crdriver.RepositoryConfig{Name: "app"})
	require.NoError(t, err)

	_, err = cloud.ACR.PutImage(ctx, &crdriver.ImageManifest{Repository: "app", Tag: "v1", SizeBytes: 1})
	require.NoError(t, err)

	page, err := client.NewListRepositoriesPager(nil).NextPage(ctx)
	require.NoError(t, err)
	require.Len(t, page.Repositories.Names, 1)

	now := time.Now()
	got, err := cloud.Monitor.GetMetricData(ctx, mondriver.GetMetricInput{
		Namespace: "Microsoft.ContainerRegistry/registries", MetricName: "ImagePushCount", Dimensions: map[string]string{"repositoryName": "app"},
		StartTime: now.Add(-time.Hour), EndTime: now.Add(time.Hour), Period: 60, Stat: "Sum",
	})
	require.NoError(t, err)
	require.NotEmpty(t, got.Values)
}
