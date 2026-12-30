package monitor

import (
	"errors"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// TestFrozenViewIsolatedFromWrites: writes after a snapshot is frozen do not
// change what it encodes to, and need not wait for the encoding.
func TestFrozenViewIsolatedFromWrites(t *testing.T) {
	m, _ := newTestMock()
	ctx := t.Context()

	alarm := driver.AlarmConfig{
		Name: "a", Namespace: "Microsoft.Compute/virtualMachines", MetricName: "cpu", Threshold: 50, ComparisonOperator: "GreaterThanThreshold",
		Period: 60, EvaluationPeriods: 1, Stat: "Average",
	}
	cpu := func(v float64) error {
		return m.PutMetricData(ctx, []driver.MetricDatum{{Namespace: "Microsoft.Compute/virtualMachines", MetricName: "cpu", Value: v, Timestamp: m.opts.Clock.Now()}})
	}

	if err := errors.Join(
		m.CreateAlarm(ctx, alarm),
		cpu(10),
	); err != nil {
		t.Fatal(err)
	}

	err := snapshottest.Isolated(ctx, m, func() error {
		alarm.Threshold = 40

		return errors.Join(
			cpu(90),
			m.CreateAlarm(ctx, alarm),
			m.SetAlarmState(ctx, "a", "ALARM", "test"),
		)
	})
	if err != nil {
		t.Fatal(err)
	}
}
