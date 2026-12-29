package gcs

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle/lifecycletest"
)

// reentrantEngine lists the bucket before it deletes an object's bytes.
type reentrantEngine struct {
	*fakeStorageEngine
	lifecycletest.Reentrant
}

func (e *reentrantEngine) Delete(ctx context.Context, ref config.StorageRef) error {
	e.Called(ctx)

	return e.fakeStorageEngine.Delete(ctx, ref)
}

// TestUnlockEffects: only the object being deleted is held while the engine
// drops its bytes.
func TestUnlockEffects(t *testing.T) {
	eng := &reentrantEngine{fakeStorageEngine: newFakeStorageEngine()}
	m := newEngineMock(eng)
	eng.Back = func(ctx context.Context) { _ = m.PutObject(ctx, "bucket1", "other", []byte("x"), "", nil) }

	ctx := context.Background()
	requireNoError(t, m.CreateBucket(ctx, "bucket1"))
	// A soft-deleted object would keep its bytes.
	requireNoError(t, m.SetBucketSoftDeletePolicyGCS(ctx, "bucket1", 0))
	requireNoError(t, m.PutObject(ctx, "bucket1", "k", []byte("x"), "", nil))

	lifecycletest.Returns(t, &eng.Reentrant, func(ctx context.Context) error { return m.DeleteObject(ctx, "bucket1", "k") })
}
