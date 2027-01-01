package memorydb

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/lifecycle/lifecycletest"
	mdbdriver "github.com/stackshy/cloudemu/v2/services/memorydb/driver"
)

func TestUnlockEffects(t *testing.T) {
	m := newTestMock()

	mon := &lifecycletest.Monitoring{}
	mon.Back = func(ctx context.Context) { _, _ = m.DeleteCluster(ctx, "none", "") }
	m.SetMonitoring(mon)

	lifecycletest.Deferred(t, &mon.Reentrant, func(ctx context.Context) error {
		_, err := m.CreateCluster(ctx, mdbdriver.CreateClusterConfig{Name: "c1", NumShards: 1})
		return err
	})
}
