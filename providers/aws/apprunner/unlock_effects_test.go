package apprunner_test

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/lifecycle/lifecycletest"
)

func TestUnlockEffects(t *testing.T) {
	m := newMock()

	arn := mustService(t, m).ServiceArn

	mon := &lifecycletest.Monitoring{}
	mon.Back = func(ctx context.Context) {
		_, _ = m.PauseService(ctx, "arn:aws:apprunner:us-east-1:123456789012:service/none/1")
	}
	m.SetMonitoring(mon)

	in := sampleService()
	in.ServiceName = "second"

	lifecycletest.Deferred(t, &mon.Reentrant, func(ctx context.Context) error {
		_, err := m.CreateService(ctx, in)
		return err
	})
	lifecycletest.Deferred(t, &mon.Reentrant, func(ctx context.Context) error {
		_, err := m.PauseService(ctx, arn)
		return err
	})
}
