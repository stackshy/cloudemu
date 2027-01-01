package alloydb

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/lifecycle/lifecycletest"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

func TestUnlockEffects(t *testing.T) {
	m := newTestMock()
	mon := &lifecycletest.Monitoring{}
	mon.Back = func(ctx context.Context) { _, _ = m.DescribeClusters(ctx, nil) }
	m.SetMonitoring(mon)

	_, err := m.CreateCluster(context.Background(), rdsdriver.ClusterConfig{ID: "c1"})
	requireNoError(t, err)

	lifecycletest.Deferred(t, &mon.Reentrant, func(ctx context.Context) error {
		_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "i1", ClusterID: "c1", InstanceClass: "4-vcpu"})

		return err
	})
}
