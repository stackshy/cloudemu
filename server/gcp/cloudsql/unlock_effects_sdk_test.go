package cloudsql_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"
	sqladmin "google.golang.org/api/sqladmin/v1"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestUnlockEffectsSDK checks that the metrics of a call are there when the
// reply is.
func TestUnlockEffectsSDK(t *testing.T) {
	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{CloudSQL: cloud.CloudSQL, Operations: cloud.Operations}))
	t.Cleanup(ts.Close)

	ctx := context.Background()
	svc, err := sqladmin.NewService(ctx, option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	require.NoError(t, err)

	op, err := svc.Instances.Insert("demo", &sqladmin.DatabaseInstance{
		Name: "orders", DatabaseVersion: "POSTGRES_15", Region: "us-central1", RootPassword: "secret-pass",
		Settings: &sqladmin.Settings{Tier: "db-custom-2-8192"},
	}).Context(ctx).Do()
	require.NoError(t, err)

	got, err := svc.Operations.Get("demo", op.Name).Context(ctx).Do()
	require.NoError(t, err)
	require.Equal(t, "DONE", got.Status)

	metrics, err := cloud.CloudMonitoring.ListMetrics(ctx, "cloudsql.googleapis.com")
	require.NoError(t, err)
	require.Contains(t, metrics, "database/cpu/utilization")
}
