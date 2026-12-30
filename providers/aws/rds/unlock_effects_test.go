package rds

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/lifecycle/lifecycletest"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

type reentrantTopic struct{ lifecycletest.Reentrant }

func (r *reentrantTopic) PublishExternal(ctx context.Context, _, _ string) error {
	r.Called(ctx)

	return nil
}

func TestUnlockEffects(t *testing.T) {
	m := newTestMock()
	back := func(ctx context.Context) { _ = m.RebootInstance(ctx, "none") }

	mon, topic := &lifecycletest.Monitoring{}, &reentrantTopic{}
	mon.Back, topic.Back = back, back
	m.SetMonitoring(mon)
	m.SetSNSPublisher(topic)

	_, err := m.CreateEventSubscription(context.Background(), rdsdriver.EventSubscriptionConfig{
		Name: "all", SnsTopicARN: "arn:aws:sns:us-east-1:123456789012:t", Enabled: true,
	})
	requireNoError(t, err)

	instance := rdsdriver.InstanceConfig{ID: "db1", Engine: "mysql", MasterUsername: "admin", MasterUserPassword: "password1"}
	calls := []struct {
		name string
		call func(ctx context.Context) error
	}{
		{"create", func(ctx context.Context) error { _, err := m.CreateInstance(ctx, instance); return err }},
		{"reboot", func(ctx context.Context) error { return m.RebootInstance(ctx, "db1") }},
		{"stop", func(ctx context.Context) error { return m.StopInstance(ctx, "db1") }},
	}

	for _, c := range calls {
		t.Run(c.name, func(t *testing.T) {
			before := topic.Calls()

			lifecycletest.Deferred(t, &mon.Reentrant, c.call)

			if topic.Calls() == before {
				t.Error("no event notification")
			}
		})
	}
}
