package cloudwatch

import (
	"bytes"
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// TestSnapshotRestoreRoundTrip proves the CloudWatch mock serializes its entire
// state (metric buffer, alarms, and dashboards) and restores it into a fresh
// mock identity-preservingly.
func TestSnapshotRestoreRoundTrip(t *testing.T) {
	ctx := context.Background()

	src := newTestMock()

	requireNoError(t, src.PutMetricData(ctx, []driver.MetricDatum{{
		Namespace: "AWS/EC2", MetricName: "CPUUtilization", Value: 42, Unit: "Percent",
		Dimensions: map[string]string{"InstanceId": "i-123"},
	}}))

	requireNoError(t, src.CreateAlarm(ctx, driver.AlarmConfig{
		Name: "high-cpu", Namespace: "AWS/EC2", MetricName: "CPUUtilization",
		ComparisonOperator: "GreaterThanThreshold", Threshold: 80, Period: 60,
		EvaluationPeriods: 1, Stat: "Average",
	}))

	requireNoError(t, src.PutDashboard(ctx, "ops", `{"widgets":[]}`))

	data, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	requireNoError(t, err)

	dst := newTestMock()
	requireNoError(t, dst.Restore(ctx, data))

	data2, err := snapshottest.Take(ctx, dst, snapshot.Options{IncludeBodies: true})
	requireNoError(t, err)

	if !bytes.Equal(data.State, data2.State) {
		t.Fatalf("snapshot not stable across restore:\n first=%s\nsecond=%s", data.State, data2.State)
	}

	alarms, err := dst.DescribeAlarms(ctx, []string{"high-cpu"})
	requireNoError(t, err)
	if len(alarms) != 1 || alarms[0].Name != "high-cpu" {
		t.Fatalf("restored alarms = %v, want name high-cpu", alarms)
	}

	dash, err := dst.GetDashboard(ctx, "ops")
	requireNoError(t, err)
	if dash == nil {
		t.Fatalf("restored dashboard ops = nil")
	}
}

// TestSnapshotEmpty confirms a fresh mock snapshots and restores without error.
func TestSnapshotEmpty(t *testing.T) {
	ctx := context.Background()

	src := newTestMock()

	data, err := snapshottest.Take(ctx, src, snapshot.Options{})
	requireNoError(t, err)

	dst := newTestMock()
	requireNoError(t, dst.Restore(ctx, data))

	data2, err := snapshottest.Take(ctx, dst, snapshot.Options{})
	requireNoError(t, err)

	if !bytes.Equal(data.State, data2.State) {
		t.Fatalf("empty snapshot not stable: %s vs %s", data.State, data2.State)
	}
}
