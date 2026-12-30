package s3

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/lifecycle/lifecycletest"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

type reentrantLambda struct{ lifecycletest.Reentrant }

func (l *reentrantLambda) InvokeExternal(ctx context.Context, _ string, _ []byte) error {
	l.Called(ctx)

	return nil
}

func TestUnlockEffects(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	requireNoError(t, m.CreateBucket(ctx, "b"))
	requireNoError(t, m.PutBucketNotification(ctx, "b", []driver.BucketNotification{{
		Target: driver.NotifyLambda, ARN: "arn:aws:lambda:us-east-1:123456789012:function:f", Events: []string{"s3:ObjectCreated:*"},
	}}))

	fn := &reentrantLambda{}
	fn.Back = func(ctx context.Context) {
		if fn.Calls() == 1 {
			_ = m.PutObject(ctx, "b", "k", []byte("2"), "", nil)
			_ = m.DeleteObject(ctx, "b", "k")
		}
	}
	m.SetLambdaInvoker(fn)

	lifecycletest.Returns(t, &fn.Reentrant, func(ctx context.Context) error {
		return m.PutObject(ctx, "b", "k", []byte("1"), "", nil)
	})
}
