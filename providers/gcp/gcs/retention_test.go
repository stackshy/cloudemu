package gcs

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newClockedMock returns a Mock plus the FakeClock backing it, so retention
// math can be driven deterministically by advancing time.
func newClockedMock(t *testing.T) (*Mock, *config.FakeClock) {
	t.Helper()

	clk := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(config.WithClock(clk), config.WithRegion("us-central1"), config.WithProjectID("test-project"))

	return New(opts), clk
}

func isImmutable(err error) bool {
	reason := cerrors.ReasonOf(err)

	return cerrors.IsPermissionDenied(err) &&
		(reason == driver.GCSReasonRetentionPolicyNotMet || reason == driver.GCSReasonObjectUnderActiveHold)
}

func mustPut(t *testing.T, m *Mock, bucket, key string) {
	t.Helper()

	_, err := m.PutObjectGCS(context.Background(), bucket, key, []byte("payload"), "text/plain", nil, nil, driver.GCSPrecondition{})
	require.NoError(t, err)
}

// TestRetentionPolicyBlocksDeleteUntilElapsed proves an object cannot be deleted
// before its retention period elapses, and can be deleted once the FakeClock is
// advanced past it.
func TestRetentionPolicyBlocksDeleteUntilElapsed(t *testing.T) {
	ctx := context.Background()
	m, clk := newClockedMock(t)

	require.NoError(t, m.CreateBucket(ctx, "bucket"))
	mustPut(t, m, "bucket", "obj")

	const period = int64(3600) // 1 hour

	require.NoError(t, m.SetBucketRetentionPolicyGCS(ctx, "bucket", period))

	// Delete before the period elapses is blocked.
	err := m.DeleteObjectGCS(ctx, "bucket", "obj", nil, driver.GCSPrecondition{})
	require.Error(t, err)
	assert.True(t, isImmutable(err), "expected an immutable object, got %v", err)

	// Halfway through: still blocked.
	clk.Advance(30 * time.Minute)
	assert.True(t, isImmutable(m.DeleteObjectGCS(ctx, "bucket", "obj", nil, driver.GCSPrecondition{})))

	// Past the period: delete succeeds.
	clk.Advance(31 * time.Minute)
	require.NoError(t, m.DeleteObjectGCS(ctx, "bucket", "obj", nil, driver.GCSPrecondition{}))
}

// TestRetentionPolicyBlocksOverwrite proves a retained object cannot be
// overwritten until its retention elapses.
func TestRetentionPolicyBlocksOverwrite(t *testing.T) {
	ctx := context.Background()
	m, clk := newClockedMock(t)

	require.NoError(t, m.CreateBucket(ctx, "bucket"))
	mustPut(t, m, "bucket", "obj")
	require.NoError(t, m.SetBucketRetentionPolicyGCS(ctx, "bucket", 3600))

	_, err := m.PutObjectGCS(ctx, "bucket", "obj", []byte("new"), "text/plain", nil, nil, driver.GCSPrecondition{})
	require.Error(t, err)
	assert.True(t, isImmutable(err))

	// Copy overwrite is blocked too.
	require.NoError(t, m.CreateBucket(ctx, "src"))
	mustPut(t, m, "src", "s")
	err = m.CopyObject(ctx, "bucket", "obj", driver.CopySource{Bucket: "src", Key: "s"})
	require.Error(t, err)
	assert.True(t, isImmutable(err))

	clk.Advance(2 * time.Hour)
	_, err = m.PutObjectGCS(ctx, "bucket", "obj", []byte("new"), "text/plain", nil, nil, driver.GCSPrecondition{})
	require.NoError(t, err)
}

// TestRetentionLockCannotShortenOrRemove proves a locked retention policy can
// only be increased, never shortened or removed.
func TestRetentionLockCannotShortenOrRemove(t *testing.T) {
	ctx := context.Background()
	m, _ := newClockedMock(t)

	require.NoError(t, m.CreateBucket(ctx, "bucket"))
	require.NoError(t, m.SetBucketRetentionPolicyGCS(ctx, "bucket", 3600))
	require.NoError(t, m.LockBucketRetentionPolicyGCS(ctx, "bucket"))

	pol, err := m.BucketRetentionPolicyGCS(ctx, "bucket")
	require.NoError(t, err)
	require.NotNil(t, pol)
	assert.True(t, pol.IsLocked)
	assert.Equal(t, int64(3600), pol.RetentionPeriod)

	// Shorten is rejected.
	assert.True(t, isImmutable(m.SetBucketRetentionPolicyGCS(ctx, "bucket", 60)))
	// Remove (period 0) is rejected.
	assert.True(t, isImmutable(m.SetBucketRetentionPolicyGCS(ctx, "bucket", 0)))

	// Increase is allowed.
	require.NoError(t, m.SetBucketRetentionPolicyGCS(ctx, "bucket", 7200))

	pol, err = m.BucketRetentionPolicyGCS(ctx, "bucket")
	require.NoError(t, err)
	assert.Equal(t, int64(7200), pol.RetentionPeriod)
}

// TestTemporaryHoldBlocksDeleteAndOverwrite proves a temporary hold blocks
// deletion/overwrite even when no retention applies (or after it elapses), and
// releasing it re-enables both.
func TestTemporaryHoldBlocksDeleteAndOverwrite(t *testing.T) {
	ctx := context.Background()
	m, clk := newClockedMock(t)

	require.NoError(t, m.CreateBucket(ctx, "bucket"))
	mustPut(t, m, "bucket", "obj")

	setHold(t, m, "bucket", "obj", boolPtr(true), nil)

	// Blocked regardless of elapsed time.
	clk.Advance(24 * time.Hour)
	assert.True(t, isImmutable(m.DeleteObjectGCS(ctx, "bucket", "obj", nil, driver.GCSPrecondition{})))

	_, err := m.PutObjectGCS(ctx, "bucket", "obj", []byte("x"), "text/plain", nil, nil, driver.GCSPrecondition{})
	assert.True(t, isImmutable(err))

	// Release the hold: delete now succeeds.
	setHold(t, m, "bucket", "obj", boolPtr(false), nil)
	require.NoError(t, m.DeleteObjectGCS(ctx, "bucket", "obj", nil, driver.GCSPrecondition{}))
}

// TestEventBasedHoldBlocksAndResetsRetentionClock proves an event-based hold
// blocks deletion and, on release, restarts the retention clock from the release
// instant.
func TestEventBasedHoldBlocksAndResetsRetentionClock(t *testing.T) {
	ctx := context.Background()
	m, clk := newClockedMock(t)

	require.NoError(t, m.CreateBucket(ctx, "bucket"))
	mustPut(t, m, "bucket", "obj")
	require.NoError(t, m.SetBucketRetentionPolicyGCS(ctx, "bucket", 3600))

	// Put the object under an event-based hold.
	setHold(t, m, "bucket", "obj", nil, boolPtr(true))

	// Blocked while held, even after the original retention window would elapse.
	clk.Advance(2 * time.Hour)
	assert.True(t, isImmutable(m.DeleteObjectGCS(ctx, "bucket", "obj", nil, driver.GCSPrecondition{})))

	// Release the hold: the retention clock restarts from now, so the object is
	// still retained for a fresh full period.
	setHold(t, m, "bucket", "obj", nil, boolPtr(false))
	assert.True(t, isImmutable(m.DeleteObjectGCS(ctx, "bucket", "obj", nil, driver.GCSPrecondition{})),
		"retention clock must restart on event-based hold release")

	// Not yet elapsed halfway into the fresh window.
	clk.Advance(30 * time.Minute)
	assert.True(t, isImmutable(m.DeleteObjectGCS(ctx, "bucket", "obj", nil, driver.GCSPrecondition{})))

	// Past the fresh full period from release: delete succeeds.
	clk.Advance(31 * time.Minute)
	require.NoError(t, m.DeleteObjectGCS(ctx, "bucket", "obj", nil, driver.GCSPrecondition{}))
}

func setHold(t *testing.T, m *Mock, bucket, key string, temp, event *bool) {
	t.Helper()

	_, err := m.UpdateObjectGCS(context.Background(), bucket, key, driver.GCSObjectUpdate{
		TemporaryHold:  temp,
		EventBasedHold: event,
	}, driver.GCSPrecondition{})
	require.NoError(t, err)
}

func TestRetentionLockMetageneration(t *testing.T) {
	ctx := t.Context()
	m, _ := newClockedMock(t)
	require.NoError(t, m.CreateBucket(ctx, "lock-me"))
	require.NoError(t, m.SetBucketRetentionPolicyGCS(ctx, "lock-me", 60))
	before, err := m.BucketAttrsGCS(ctx, "lock-me")
	require.NoError(t, err)
	requireCode(t, m.LockBucketRetentionPolicyIfGCS(ctx, "lock-me", nil), cerrors.InvalidArgument)
	stale := before.Metageneration + 1
	err = m.LockBucketRetentionPolicyIfGCS(ctx, "lock-me", &stale)
	require.Equal(t, driver.GCSReasonConditionNotMet, cerrors.ReasonOf(err))
	policy, err := m.BucketRetentionPolicyGCS(ctx, "lock-me")
	require.NoError(t, err)
	require.False(t, policy.IsLocked)
	require.NoError(t, m.LockBucketRetentionPolicyIfGCS(ctx, "lock-me", &before.Metageneration))
	after, err := m.BucketAttrsGCS(ctx, "lock-me")
	require.NoError(t, err)
	assert.Equal(t, before.Metageneration+1, after.Metageneration)
}

// TestRetentionChangeAdvancesMetageneration: a value read before a policy change
// cannot lock the changed policy, and creation does not advance it.
func TestRetentionChangeAdvancesMetageneration(t *testing.T) {
	ctx := context.Background()
	m, _ := newClockMock(t)

	require.NoError(t, m.SetInitialRetentionPolicyGCS(ctx, "bkt", 10))
	before, err := m.BucketAttrsGCS(ctx, "bkt")
	require.NoError(t, err)
	assert.EqualValues(t, 1, before.Metageneration)

	require.NoError(t, m.SetBucketRetentionPolicyGCS(ctx, "bkt", 20))

	err = m.LockBucketRetentionPolicyIfGCS(ctx, "bkt", &before.Metageneration)
	assert.True(t, cerrors.IsFailedPrecondition(err), "got %v", err)

	after, err := m.BucketAttrsGCS(ctx, "bkt")
	require.NoError(t, err)
	assert.EqualValues(t, 2, after.Metageneration)
}

// TestRestoredLegacyBucketLockAdvances: a bucket saved without a metageneration
// restores at 1, so a lock moves it past the value the caller read.
func TestRestoredLegacyBucketLockAdvances(t *testing.T) {
	ctx := context.Background()
	src, _ := newClockMock(t)
	require.NoError(t, src.editSettings("bkt", func(s *bucketSettings) error {
		s.metageneration, s.retentionPeriod = 0, 10
		return nil
	}))

	seg, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	require.NoError(t, err)

	dst, _ := newClockMock(t)
	require.NoError(t, dst.Restore(ctx, seg))

	one := int64(1)
	require.NoError(t, dst.LockBucketRetentionPolicyIfGCS(ctx, "bkt", &one))

	err = dst.LockBucketRetentionPolicyIfGCS(ctx, "bkt", &one)
	assert.True(t, cerrors.IsFailedPrecondition(err), "got %v", err)
}
