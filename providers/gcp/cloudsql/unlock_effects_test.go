package cloudsql

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/lifecycle/lifecycletest"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

func TestUnlockEffects(t *testing.T) {
	m := newTestMock()
	mon := &lifecycletest.Monitoring{}
	mon.Back = func(ctx context.Context) { _ = m.RebootInstance(ctx, "none") }
	m.SetMonitoring(mon)

	calls := []struct {
		name string
		call func(ctx context.Context) error
	}{
		{"create", func(ctx context.Context) error {
			_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "db1", Engine: "MYSQL_8_0", HighAvailabilityMode: "REGIONAL"})

			return err
		}},
		{"reboot", func(ctx context.Context) error { return m.RebootInstance(ctx, "db1") }},
		{"failover", func(ctx context.Context) error { return m.FailoverInstance(ctx, "db1") }},
		{"stop", func(ctx context.Context) error { return m.StopInstance(ctx, "db1") }},
		{"start", func(ctx context.Context) error { return m.StartInstance(ctx, "db1") }},
	}

	for _, c := range calls {
		t.Run(c.name, func(t *testing.T) { lifecycletest.Deferred(t, &mon.Reentrant, c.call) })
	}
}
