package sns

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/lifecycle/lifecycletest"
	"github.com/stackshy/cloudemu/v2/services/notification/driver"
)

type reentrantLambda struct{ lifecycletest.Reentrant }

func (l *reentrantLambda) InvokeExternal(ctx context.Context, _ string, _ []byte) error {
	l.Called(ctx)

	return nil
}

func TestUnlockEffects(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	topic, err := m.CreateTopic(ctx, driver.TopicConfig{Name: "t"})
	if err != nil {
		t.Fatal(err)
	}

	subscribe := func(ctx context.Context, function string) error {
		_, err := m.Subscribe(ctx, driver.SubscriptionConfig{
			TopicID: topic.Name, Protocol: "lambda", Endpoint: "arn:aws:lambda:us-east-1:123456789012:function:" + function,
		})

		return err
	}

	if err := subscribe(ctx, "f"); err != nil {
		t.Fatal(err)
	}

	fn := &reentrantLambda{}
	fn.Back = func(ctx context.Context) { _ = subscribe(ctx, "other") }
	m.SetLambdaInvoker(fn)

	lifecycletest.Returns(t, &fn.Reentrant, func(ctx context.Context) error {
		_, err := m.Publish(ctx, driver.PublishInput{TopicID: topic.Name, Message: "m"})
		return err
	})
}
