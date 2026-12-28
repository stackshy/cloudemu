package servicebus

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/lifecycle/lifecycletest"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

func TestUnlockEffects(t *testing.T) {
	m, _ := newTestMock()
	q, err := m.CreateQueue(context.Background(), driver.QueueConfig{Name: "q"})
	if err != nil {
		t.Fatal(err)
	}

	mon := &lifecycletest.Monitoring{}
	mon.Back = func(ctx context.Context) { _, _ = m.GetQueueInfo(ctx, q.URL) }
	m.SetMonitoring(mon)

	lifecycletest.Deferred(t, &mon.Reentrant, func(ctx context.Context) error {
		_, err := m.SendMessage(ctx, driver.SendMessageInput{QueueURL: q.URL, Body: "hi"})

		return err
	})
	lifecycletest.Deferred(t, &mon.Reentrant, func(ctx context.Context) error {
		_, err := m.ReceiveMessages(ctx, driver.ReceiveMessageInput{QueueURL: q.URL, MaxMessages: 1})

		return err
	})
}
