package redshift

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/lifecycle/lifecycletest"
	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

func TestUnlockEffects(t *testing.T) {
	m := newTestMock()

	mon := &lifecycletest.Monitoring{}
	mon.Back = func(ctx context.Context) { _ = m.RebootCluster(ctx, "none") }
	m.SetMonitoring(mon)

	_, err := m.CreateCluster(context.Background(), rdbdriver.ClusterConfig{
		ID: "wh", MasterUsername: "admin", MasterUserPassword: "Password1",
	})
	requireNoError(t, err)

	lifecycletest.Deferred(t, &mon.Reentrant, func(ctx context.Context) error { return m.RebootCluster(ctx, "wh") })
}
