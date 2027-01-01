package blobstorage

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/lifecycle/lifecycletest"
)

func TestUnlockEffects(t *testing.T) {
	m := newTestMock()
	mon := &lifecycletest.Monitoring{}
	mon.Back = func(ctx context.Context) { _, _ = m.ListBuckets(ctx) }
	m.SetMonitoring(mon)

	if err := m.CreateBucket(context.Background(), "c"); err != nil {
		t.Fatal(err)
	}

	lifecycletest.Deferred(t, &mon.Reentrant, func(ctx context.Context) error {
		return m.PutObject(ctx, "c", "k", []byte("x"), "text/plain", nil)
	})
	lifecycletest.Deferred(t, &mon.Reentrant, func(ctx context.Context) error {
		_, err := m.GetObject(ctx, "c", "k")

		return err
	})
}
