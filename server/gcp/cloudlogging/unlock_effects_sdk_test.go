package cloudlogging_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	logging "google.golang.org/api/logging/v2"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestUnlockEffectsSDK checks that the metrics of a call are there when the
// reply is.
func TestUnlockEffectsSDK(t *testing.T) {
	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{CloudLogging: cloud.CloudLogging, Operations: cloud.Operations}))
	t.Cleanup(ts.Close)

	ctx := context.Background()
	svc, err := logging.NewService(ctx, option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	require.NoError(t, err)

	_, err = svc.Entries.Write(&logging.WriteLogEntriesRequest{
		LogName: "projects/demo/logs/app", Resource: &logging.MonitoredResource{Type: "global"},
		Entries: []*logging.LogEntry{{TextPayload: "hi"}},
	}).Context(ctx).Do()
	require.NoError(t, err)

	got, err := svc.Entries.List(&logging.ListLogEntriesRequest{ResourceNames: []string{"projects/demo"}}).Context(ctx).Do()
	require.NoError(t, err)
	require.Len(t, got.Entries, 1)

	metrics, err := cloud.CloudMonitoring.ListMetrics(ctx, "logging.googleapis.com")
	require.NoError(t, err)
	require.Contains(t, metrics, "byte_count")
}
