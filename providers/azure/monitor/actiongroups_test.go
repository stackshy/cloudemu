package monitor

import (
	"context"
	"fmt"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/monitoring/alarmeval"
	"github.com/stackshy/cloudemu/v2/internal/outbound/outboundtest"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestActionGroupDoesNotBlockAlert: the write that fires an alert returns while
// the action group's webhooks hang, and a restore and a close both end the
// deliveries of the state they replace.
func TestActionGroupDoesNotBlockAlert(t *testing.T) {
	const (
		group     = "/subscriptions/s/resourceGroups/rg/providers/microsoft.insights/actionGroups/ops"
		receivers = maxDeliveries + 10
	)

	ctx := context.Background()
	m, _ := newTestMock()
	hook := outboundtest.Hang(t)

	hooks := make([]any, receivers)
	for i := range hooks {
		hooks[i] = map[string]any{"name": fmt.Sprintf("hook%d", i), "serviceUri": hook.URL}
	}

	m.RegisterActionGroup(group, map[string]any{"webhookReceivers": hooks})

	require.NoError(t, m.CreateAlarm(ctx, driver.AlarmConfig{
		Name: "cpu-hot", Namespace: "ns", MetricName: "cpu", ComparisonOperator: "GreaterThanThreshold",
		Period: 60, EvaluationPeriods: 1, Stat: "Average", AlarmActions: []string{group},
	}))

	seg, err := snapshottest.Take(ctx, m, snapshot.Options{})
	require.NoError(t, err)

	fire := func() {
		require.NoError(t, m.SetAlarmState(ctx, "cpu-hot", alarmeval.StateOK, "test"))
		require.NoError(t, m.SetAlarmState(ctx, "cpu-hot", alarmeval.StateAlarm, "test"))
	}

	outboundtest.CheckQueued(t, hook, maxDeliveries, fire, func() error { return m.Restore(ctx, seg) })
	outboundtest.CheckQueued(t, hook, maxDeliveries, fire, m.Close)
	assert.Len(t, m.ActionGroupDeliveries(), 2*receivers, "every receiver is recorded when the alert fires")
}
