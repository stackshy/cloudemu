package aks

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/lifecycle/lifecycletest"
	"github.com/stackshy/cloudemu/v2/services/aks/driver"
)

func TestUnlockEffects(t *testing.T) {
	m := newTestMock()
	mon := &lifecycletest.Monitoring{}
	mon.Back = func(ctx context.Context) { _, _ = m.GetCluster(ctx, "rg", "c") }
	m.SetMonitoring(mon)

	lifecycletest.Deferred(t, &mon.Reentrant, func(ctx context.Context) error {
		_, err := m.CreateOrUpdateCluster(ctx, driver.ClusterInput{ResourceGroup: "rg", Name: "c", Location: "eastus"})

		return err
	})
}
