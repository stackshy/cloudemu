package oci_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/oracle/oci-go-sdk/v65/common"
	ocimon "github.com/oracle/oci-go-sdk/v65/monitoring"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	ociprovider "github.com/stackshy/cloudemu/v2/providers/oci"
	ociserver "github.com/stackshy/cloudemu/v2/server/oci"
)

const sdkMetricNamespace = "sdk_app"

// monitoringSDK serves an OCI provider on a fake clock and returns the SDK's
// Monitoring client for it.
func monitoringSDK(t *testing.T) (ocimon.MonitoringClient, *ociprovider.Provider, *config.FakeClock) {
	t.Helper()

	clock := config.NewFakeClock(time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC))
	p := ociprovider.New(config.WithClock(clock))

	ts := httptest.NewServer(ociserver.New(ociserver.DriversFrom(p)))
	t.Cleanup(ts.Close)

	c, err := ocimon.NewMonitoringClientWithConfigurationProvider(sdkConfig(t))
	require.NoError(t, err)

	c.Host = ts.URL

	return c, p, clock
}

func sdkPost(ctx context.Context, c *ocimon.MonitoringClient, at time.Time, value float64) error {
	_, err := c.PostMetricData(ctx, ocimon.PostMetricDataRequest{
		PostMetricDataDetails: ocimon.PostMetricDataDetails{MetricData: []ocimon.MetricDataDetails{{
			Namespace: common.String(sdkMetricNamespace), CompartmentId: common.String(config.DefaultTenancyOCID),
			Name: common.String("Latency"), Dimensions: map[string]string{"host": "web-1"},
			Datapoints: []ocimon.Datapoint{{Timestamp: &common.SDKTime{Time: at}, Value: common.Float64(value)}},
		}}},
		RequestMetadata: common.RequestMetadata{RetryPolicy: &noRetry},
	})

	return err
}

// tickAll runs one tick of the provider, as serve does on its interval.
func tickAll(ctx context.Context, p *ociprovider.Provider, now time.Time) {
	for _, s := range p.Tickables() {
		s.Tick(ctx, now)
	}
}

// TestSDKMonitoringAlarmFiresOnTick creates an alarm with a pending duration,
// posts one breaching datapoint and sees ListAlarmsStatus turn FIRING when the
// pending duration has passed, with no other post.
func TestSDKMonitoringAlarmFiresOnTick(t *testing.T) {
	ctx := context.Background()
	c, p, clock := monitoringSDK(t)

	created, err := c.CreateAlarm(ctx, ocimon.CreateAlarmRequest{
		CreateAlarmDetails: ocimon.CreateAlarmDetails{
			DisplayName: common.String("slow"), CompartmentId: common.String(config.DefaultTenancyOCID),
			MetricCompartmentId: common.String(config.DefaultTenancyOCID), Namespace: common.String(sdkMetricNamespace),
			Query: common.String("Latency[5m].mean() > 80"), PendingDuration: common.String("PT1M"),
			Severity: ocimon.AlarmSeverityCritical, Destinations: []string{"ocid1.onstopic.oc1.iad.sdk"}, IsEnabled: common.Bool(true),
		},
		RequestMetadata: common.RequestMetadata{RetryPolicy: &noRetry},
	})
	require.NoError(t, err)

	status := func() ocimon.AlarmStatusSummary {
		t.Helper()

		out, err := c.ListAlarmsStatus(ctx, ocimon.ListAlarmsStatusRequest{CompartmentId: common.String(config.DefaultTenancyOCID)})
		require.NoError(t, err)
		require.Len(t, out.Items, 1)
		require.Equal(t, *created.Id, *out.Items[0].Id)

		return out.Items[0]
	}

	require.NoError(t, sdkPost(ctx, &c, clock.Now(), 95))

	clock.Advance(30 * time.Second)
	tickAll(ctx, p, clock.Now())
	assert.Equal(t, ocimon.AlarmStatusSummaryStatusOk, status().Status)

	clock.Advance(30 * time.Second)
	tickAll(ctx, p, clock.Now())

	fired := status()
	assert.Equal(t, ocimon.AlarmStatusSummaryStatusFiring, fired.Status)
	assert.True(t, fired.TimestampTriggered.Equal(clock.Now()), "triggered at %v", fired.TimestampTriggered)
}

// TestSDKMonitoringMetricData posts and summarizes metrics: they are kept by the
// minute for 90 days, and a datapoint of two hours ago is refused.
func TestSDKMonitoringMetricData(t *testing.T) {
	ctx := context.Background()
	c, _, clock := monitoringSDK(t)
	start := clock.Now()

	for _, v := range []float64{1, 2, 3} {
		require.NoError(t, sdkPost(ctx, &c, clock.Now(), v))
		clock.Advance(30 * time.Second)
	}

	read := func() []float64 {
		t.Helper()

		out, err := c.SummarizeMetricsData(ctx, ocimon.SummarizeMetricsDataRequest{
			CompartmentId: common.String(config.DefaultTenancyOCID),
			SummarizeMetricsDataDetails: ocimon.SummarizeMetricsDataDetails{
				Namespace: common.String(sdkMetricNamespace), Query: common.String("Latency[1m].sum()"),
				StartTime: &common.SDKTime{Time: start}, EndTime: &common.SDKTime{Time: start.Add(time.Hour)},
			},
		})
		require.NoError(t, err)

		var values []float64

		for _, series := range out.Items {
			assert.Equal(t, map[string]string{"host": "web-1"}, series.Dimensions)

			for _, p := range series.AggregatedDatapoints {
				values = append(values, *p.Value)
			}
		}

		return values
	}

	const day = 24 * time.Hour

	for _, age := range []time.Duration{time.Hour, 89 * day} {
		clock.Set(start.Add(age))
		assert.Equal(t, []float64{3, 3}, read(), "after %v", age)
	}

	clock.Set(start.Add(91 * day))
	assert.Empty(t, read())

	err := sdkPost(ctx, &c, clock.Now().Add(-2*time.Hour), 1)

	failure, ok := common.IsServiceError(err)
	require.True(t, ok, "error = %v", err)
	assert.Equal(t, http.StatusBadRequest, failure.GetHTTPStatusCode())
	assert.Equal(t, "InvalidParameter", failure.GetCode())
}
