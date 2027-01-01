//go:build unix

package main

import (
	"context"
	"fmt"
	"time"

	"github.com/oracle/oci-go-sdk/v65/common"
	ocimon "github.com/oracle/oci-go-sdk/v65/monitoring"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// The metric the OCI Monitoring rows post and read.
const (
	ociMetricNamespace = "rt_app"
	ociMetricName      = "Latency"
	ociMetricGroup     = "rt-fleet"
)

func ociMonitoring(inst *servetest.Instance) (ocimon.MonitoringClient, error) {
	return ociClient(inst, ocimon.NewMonitoringClientWithConfigurationProvider,
		func(c *ocimon.MonitoringClient) *common.BaseClient { return &c.BaseClient })
}

// ociCreateAlarm creates an alarm on the rows' metric, averaged over 5 minutes.
// An empty pending leaves the pending duration out.
func ociCreateAlarm(ctx context.Context, c *ocimon.MonitoringClient, name, pending string) error {
	var wait *string
	if pending != "" {
		wait = common.String(pending)
	}

	_, err := c.CreateAlarm(ctx, ocimon.CreateAlarmRequest{
		CreateAlarmDetails: ocimon.CreateAlarmDetails{
			DisplayName:         common.String(name),
			CompartmentId:       common.String(config.DefaultTenancyOCID),
			MetricCompartmentId: common.String(config.DefaultTenancyOCID),
			Namespace:           common.String(ociMetricNamespace),
			ResourceGroup:       common.String(ociMetricGroup),
			Query:               common.String(ociMetricName + "[5m].mean() > 80"),
			PendingDuration:     wait,
			Severity:            ocimon.AlarmSeverityCritical,
			Destinations:        []string{"ocid1.onstopic.oc1.iad.rt"},
			IsEnabled:           common.Bool(true),
		},
		RequestMetadata: ociNoRetry(),
	})

	return err
}

// ociAlarmStatus reads the status of the alarm called name with ListAlarmsStatus.
func ociAlarmStatus(ctx context.Context, c *ocimon.MonitoringClient, name string) (ocimon.AlarmStatusSummaryStatusEnum, error) {
	out, err := c.ListAlarmsStatus(ctx, ocimon.ListAlarmsStatusRequest{
		CompartmentId: common.String(config.DefaultTenancyOCID), RequestMetadata: ociNoRetry(),
	})
	if err != nil {
		return "", fmt.Errorf("ListAlarmsStatus: %w", err)
	}

	for i := range out.Items {
		if deref(out.Items[i].DisplayName) == name {
			return out.Items[i].Status, nil
		}
	}

	return "", fmt.Errorf("alarm %q: %w", name, errNotListed)
}

// ociPostMetric posts one datapoint per value, all of now.
func ociPostMetric(ctx context.Context, inst *servetest.Instance, values ...float64) error {
	c, err := ociMonitoring(inst)
	if err != nil {
		return err
	}

	now := &common.SDKTime{Time: time.Now().UTC()}
	points := make([]ocimon.Datapoint, 0, len(values))

	for _, v := range values {
		points = append(points, ocimon.Datapoint{Timestamp: now, Value: common.Float64(v)})
	}

	_, err = c.PostMetricData(ctx, ocimon.PostMetricDataRequest{
		PostMetricDataDetails: ocimon.PostMetricDataDetails{MetricData: []ocimon.MetricDataDetails{{
			Namespace: common.String(ociMetricNamespace), CompartmentId: common.String(config.DefaultTenancyOCID),
			ResourceGroup: common.String(ociMetricGroup), Name: common.String(ociMetricName),
			Dimensions: map[string]string{"host": "web-1"}, Datapoints: points,
			Metadata: map[string]string{"unit": "ms"},
		}}},
		RequestMetadata: ociNoRetry(),
	})

	return err
}
