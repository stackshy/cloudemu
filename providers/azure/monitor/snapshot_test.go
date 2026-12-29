package monitor

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSnapshotRestoreRoundTrip proves the Azure Monitor mock serializes its
// entire state, metric buffer, alarms, and action groups, and restores it into
// a fresh mock identity-preservingly.
func TestSnapshotRestoreRoundTrip(t *testing.T) {
	ctx := context.Background()

	src, _ := newTestMock()

	require.NoError(t, src.PutMetricData(ctx, []driver.MetricDatum{{
		Namespace: "Microsoft.Compute/virtualMachines", MetricName: "Percentage CPU",
		Value: 42, Unit: "Percent", Dimensions: map[string]string{"resourceId": "vm-1"},
	}}))

	require.NoError(t, src.CreateAlarm(ctx, driver.AlarmConfig{
		Name: "high-cpu", Namespace: "Microsoft.Compute/virtualMachines", MetricName: "Percentage CPU",
		ComparisonOperator: "GreaterThanThreshold", Threshold: 80, Period: 60,
		EvaluationPeriods: 1, Stat: "Average",
	}))

	src.RegisterActionGroup("/ag/ops", map[string]any{"enabled": true})

	data, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	require.NoError(t, err)

	dst, _ := newTestMock()
	require.NoError(t, dst.Restore(ctx, data))

	data2, err := snapshottest.Take(ctx, dst, snapshot.Options{IncludeBodies: true})
	require.NoError(t, err)

	if !bytes.Equal(data.State, data2.State) {
		t.Fatalf("snapshot not stable across restore:\n first=%s\nsecond=%s", data.State, data2.State)
	}

	alarms, err := dst.DescribeAlarms(ctx, []string{"high-cpu"})
	require.NoError(t, err)
	require.Len(t, alarms, 1)
	assert.Equal(t, "high-cpu", alarms[0].Name)
}

// TestSnapshotEmpty confirms a fresh mock snapshots and restores without error.
func TestSnapshotEmpty(t *testing.T) {
	ctx := context.Background()

	src, _ := newTestMock()

	data, err := snapshottest.Take(ctx, src, snapshot.Options{})
	require.NoError(t, err)

	dst, _ := newTestMock()
	require.NoError(t, dst.Restore(ctx, data))

	data2, err := snapshottest.Take(ctx, dst, snapshot.Options{})
	require.NoError(t, err)

	assert.True(t, bytes.Equal(data.State, data2.State))
}

// TestActivityLogSnapshot restores the Activity Log: the same events with the
// same ids and times, newest first, and new ones after them.
func TestActivityLogSnapshot(t *testing.T) {
	ctx := context.Background()
	src, clk := newTestMock()

	for _, op := range []string{"first", "second"} {
		src.RecordActivityLogEvent(&driver.ActivityLogEvent{OperationName: op, ResourceGroup: "rg"})
		clk.Advance(time.Minute)
	}

	seg, err := snapshottest.Take(ctx, src, snapshot.Options{})
	require.NoError(t, err)

	dst, dstClock := newTestMock()
	require.NoError(t, dst.Restore(ctx, seg))

	want, err := src.ListActivityLogEvents(ctx, driver.ActivityLogQuery{})
	require.NoError(t, err)

	got, err := dst.ListActivityLogEvents(ctx, driver.ActivityLogQuery{})
	require.NoError(t, err)
	assert.Equal(t, want, got)

	dstClock.Advance(time.Hour)
	dst.RecordActivityLogEvent(&driver.ActivityLogEvent{OperationName: "third", ResourceGroup: "rg"})

	events, err := dst.ListActivityLogEvents(ctx, driver.ActivityLogQuery{ResourceGroup: "rg"})
	require.NoError(t, err)
	require.Len(t, events, 3)
	assert.Equal(t, "third", events[0].OperationName)
	assert.Equal(t, "first", events[2].OperationName)
}
