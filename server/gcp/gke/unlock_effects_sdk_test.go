package gke_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	container "google.golang.org/api/container/v1"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestUnlockEffectsSDK checks that the metrics of a call are there when the
// reply is.
func TestUnlockEffectsSDK(t *testing.T) {
	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{GKE: cloud.GKE, Operations: cloud.Operations}))
	t.Cleanup(ts.Close)

	ctx := context.Background()
	svc, err := container.NewService(ctx, option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	require.NoError(t, err)

	const parent = "projects/demo/locations/us-central1"

	clusters := svc.Projects.Locations.Clusters
	_, err = clusters.Create(parent, &container.CreateClusterRequest{Cluster: &container.Cluster{Name: "prod"}}).Context(ctx).Do()
	require.NoError(t, err)

	got, err := clusters.Get(parent + "/clusters/prod").Context(ctx).Do()
	require.NoError(t, err)
	require.Equal(t, "RUNNING", got.Status)

	metrics, err := cloud.CloudMonitoring.ListMetrics(ctx, "container.googleapis.com")
	require.NoError(t, err)
	require.Contains(t, metrics, "node/count")
}
