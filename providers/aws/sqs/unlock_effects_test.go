package sqs

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/lifecycle/lifecycletest"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

func TestUnlockEffects(t *testing.T) {
	m, _ := newTestMock()
	queue := createStdQueue(m, "q")

	mon := &lifecycletest.Monitoring{}
	mon.Back = func(ctx context.Context) {
		_ = m.PurgeQueue(ctx, queue.URL)
		_, _ = m.CreateQueue(ctx, driver.QueueConfig{Name: "other"})
	}
	m.SetMonitoring(mon)

	lifecycletest.Returns(t, &mon.Reentrant, func(ctx context.Context) error {
		_, err := m.SendMessage(ctx, driver.SendMessageInput{QueueURL: queue.URL, Body: "m"})
		return err
	})
}
