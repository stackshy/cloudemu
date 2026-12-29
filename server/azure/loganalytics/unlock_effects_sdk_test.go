package loganalytics_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/services/logging/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// TestUnlockEffectsSDK checks that ingested logs and their metric are there
// when the write returns. The Log Analytics server has no ingestion or query
// path, so both go through the library's intercepted API.
func TestUnlockEffectsSDK(t *testing.T) {
	cloud := cloudemu.NewAzure()
	ctx := context.Background()

	_, err := cloud.LogAnalytics.CreateLogGroup(ctx, driver.LogGroupConfig{Name: "g"})
	require.NoError(t, err)

	_, err = cloud.LogAnalytics.CreateLogStream(ctx, "g", "s")
	require.NoError(t, err)

	err = cloud.LogAnalytics.PutLogEvents(ctx, "g", "s", []driver.LogEvent{{Timestamp: time.Now(), Message: "hi"}})
	require.NoError(t, err)

	events, err := cloud.LogAnalytics.GetLogEvents(ctx, &driver.LogQueryInput{LogGroup: "g", LogStream: "s"})
	require.NoError(t, err)
	require.Len(t, events, 1)

	now := time.Now()
	got, err := cloud.Monitor.GetMetricData(ctx, mondriver.GetMetricInput{
		Namespace: "Microsoft.OperationalInsights/workspaces", MetricName: "IngestedEvents", Dimensions: map[string]string{"logGroupName": "g"},
		StartTime: now.Add(-time.Hour), EndTime: now.Add(time.Hour), Period: 60, Stat: "Sum",
	})
	require.NoError(t, err)
	require.NotEmpty(t, got.Values)
}
