package alloydb_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	alloydb "google.golang.org/api/alloydb/v1"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestUnlockEffectsSDK checks that the metrics of a call are there when the
// reply is.
func TestUnlockEffectsSDK(t *testing.T) {
	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo"), config.WithRegion("us-central1"))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{AlloyDB: cloud.AlloyDB, Operations: cloud.Operations}))
	t.Cleanup(ts.Close)

	ctx := context.Background()
	svc, err := alloydb.NewService(ctx, option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	require.NoError(t, err)

	const parent = "projects/demo/locations/us-central1"

	clusters := svc.Projects.Locations.Clusters
	_, err = clusters.Create(parent, &alloydb.Cluster{
		DatabaseVersion: "POSTGRES_15", NetworkConfig: &alloydb.NetworkConfig{Network: "projects/demo/global/networks/default"},
	}).ClusterId("c1").Context(ctx).Do()
	require.NoError(t, err)

	op, err := clusters.Instances.Create(parent+"/clusters/c1", &alloydb.Instance{InstanceType: "PRIMARY"}).
		InstanceId("i1").Context(ctx).Do()
	require.NoError(t, err)

	got, err := svc.Projects.Locations.Operations.Get(op.Name).Context(ctx).Do()
	require.NoError(t, err)
	require.True(t, got.Done)

	metrics, err := cloud.CloudMonitoring.ListMetrics(ctx, "alloydb.googleapis.com")
	require.NoError(t, err)
	require.Contains(t, metrics, "instance/cpu/utilization")
}
