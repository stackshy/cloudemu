package gcs

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

const testBucket = "engine-lock"

// TestEngineCallDoesNotHoldBucketLock stops each write in the middle of its
// engine call and writes another object of the bucket meanwhile: a real engine
// can take seconds, and other clients must not wait for it.
func TestEngineCallDoesNotHoldBucketLock(t *testing.T) {
	ctx := context.Background()

	for _, tc := range []struct {
		name, call string
		op         func(m *Mock) error
	}{
		{"put", "storage.Put", func(m *Mock) error {
			return m.PutObject(ctx, testBucket, "new", []byte("x"), "text/plain", nil)
		}},
		{"copy", "storage.Copy", func(m *Mock) error {
			return m.CopyObject(ctx, testBucket, "new", driver.CopySource{Bucket: testBucket, Key: "a"})
		}},
		{"delete", "storage.Delete", func(m *Mock) error { return m.DeleteObject(ctx, testBucket, "a") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := &enginetest.Recorder{}
			m := newEngineMock(rec.Storage())
			require.NoError(t, m.CreateBucket(ctx, testBucket))
			require.NoError(t, m.SetBucketSoftDeletePolicyGCS(ctx, testBucket, 0))
			require.NoError(t, m.PutObject(ctx, testBucket, "a", []byte("hello"), "text/plain", nil))

			rec.During(t, tc.call, func() error { return tc.op(m) }, func() error {
				return m.PutObject(ctx, testBucket, "other", []byte("y"), "text/plain", nil)
			})
		})
	}
}
