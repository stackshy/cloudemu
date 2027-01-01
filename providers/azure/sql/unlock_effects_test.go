package sql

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

	if _, err := m.CreateCluster(context.Background(), rdsdriver.ClusterConfig{ID: "srv1"}); err != nil {
		t.Fatal(err)
	}

	calls := []struct {
		name string
		call func(ctx context.Context) error
	}{
		{"create", func(ctx context.Context) error {
			_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "db1", ClusterID: "srv1"})
			return err
		}},
		{"reboot", func(ctx context.Context) error { return m.RebootInstance(ctx, "db1") }},
		{"stop", func(ctx context.Context) error { return m.StopInstance(ctx, "db1") }},
		{"start", func(ctx context.Context) error { return m.StartInstance(ctx, "db1") }},
		{"elastic pool", func(ctx context.Context) error {
			_, err := m.CreateElasticPool(ctx, rdsdriver.ElasticPoolConfig{Server: "srv1", Name: "p"})

			return err
		}},
		{"managed instance", func(ctx context.Context) error {
			_, err := m.CreateManagedInstance(ctx, rdsdriver.ManagedInstanceConfig{Name: "mi1", SubnetID: "/subnets/s"})

			return err
		}},
		{"managed instance failover", func(ctx context.Context) error { return m.FailoverManagedInstance(ctx, "mi1") }},
	}

	for _, c := range calls {
		t.Run(c.name, func(t *testing.T) { lifecycletest.Deferred(t, &mon.Reentrant, c.call) })
	}
}
