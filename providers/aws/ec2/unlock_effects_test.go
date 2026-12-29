package ec2

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/lifecycle/lifecycletest"
)

func TestUnlockEffects(t *testing.T) {
	m := newTestMock()

	run, err := m.RunInstances(context.Background(), defaultConfig(), 1)
	if err != nil {
		t.Fatal(err)
	}

	ids := []string{run[0].ID}

	mon := &lifecycletest.Monitoring{}
	mon.Back = func(ctx context.Context) {
		if mon.Calls() == 1 {
			_ = m.TerminateInstances(ctx, ids)
		}
	}
	m.SetMonitoring(mon)

	lifecycletest.Returns(t, &mon.Reentrant, func(ctx context.Context) error { return m.StopInstances(ctx, ids) })
}
