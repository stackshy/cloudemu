package gcs

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

func TestSoftDeleteExpiryAndSnapshot(t *testing.T) {
	ctx := context.Background()
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	m := New(config.NewOptions(config.WithClock(clock)))
	requireNoError(t, m.CreateBucket(ctx, "bkt"))
	requireNoError(t, m.PutObject(ctx, "bkt", "k", []byte("one"), "text/plain", nil))
	requireNoError(t, m.DeleteObject(ctx, "bkt", "k"))

	list, err := m.ListSoftDeletedGCS(ctx, "bkt", &driver.ListOptions{})
	requireNoError(t, err)
	assertEqual(t, 1, len(list.Objects))

	// State survives a snapshot round trip.
	raw, err := snapshottest.Take(ctx, m, snapshot.Options{IncludeBodies: true})
	requireNoError(t, err)

	restored := New(config.NewOptions(config.WithClock(clock)))
	requireNoError(t, restored.Restore(ctx, raw))

	info, err := restored.RestoreObjectGCS(ctx, "bkt", "k", list.Objects[0].Generation, driver.GCSPrecondition{})
	requireNoError(t, err)

	obj, err := restored.GetObject(ctx, "bkt", "k")
	requireNoError(t, err)
	assertEqual(t, "one", string(obj.Data))
	assertEqual(t, "STANDARD", info.StorageClass)

	clock.Advance(8 * 24 * time.Hour)

	list, err = restored.ListSoftDeletedGCS(ctx, "bkt", &driver.ListOptions{})
	requireNoError(t, err)
	assertEqual(t, 0, len(list.Objects))
}

func TestSoftDeletedBytesSurviveOverwriteWithEngine(t *testing.T) {
	ctx := context.Background()
	m := New(config.NewOptions(config.WithStorageEngine(newFakeStorageEngine())))
	requireNoError(t, m.CreateBucket(ctx, "bkt"))
	requireNoError(t, m.PutObject(ctx, "bkt", "k", []byte("first"), "text/plain", nil))
	requireNoError(t, m.PutObject(ctx, "bkt", "k", []byte("second"), "text/plain", nil))

	list, err := m.ListSoftDeletedGCS(ctx, "bkt", &driver.ListOptions{})
	requireNoError(t, err)
	assertEqual(t, 1, len(list.Objects))

	_, err = m.RestoreObjectGCS(ctx, "bkt", "k", list.Objects[0].Generation, driver.GCSPrecondition{})
	requireNoError(t, err)

	obj, err := m.GetObject(ctx, "bkt", "k")
	requireNoError(t, err)
	assertEqual(t, "first", string(obj.Data))
}

func TestObjectRetentionLockedMode(t *testing.T) {
	ctx := context.Background()
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	m := New(config.NewOptions(config.WithClock(clock)))
	requireNoError(t, m.CreateBucket(ctx, "bkt"))
	requireNoError(t, m.EnableObjectRetentionGCS(ctx, "bkt"))
	requireNoError(t, m.PutObject(ctx, "bkt", "k", []byte("x"), "text/plain", nil))

	set := func(mode, until string, override bool) error {
		_, err := m.UpdateObjectGCS(ctx, "bkt", "k", driver.GCSObjectUpdate{
			Retention:                 &driver.GCSObjectRetention{Mode: mode, RetainUntilTime: until},
			OverrideUnlockedRetention: override,
		}, driver.GCSPrecondition{})

		return err
	}

	requireNoError(t, set("Locked", "2026-02-01T00:00:00Z", false))
	assertEqual(t, true, cerrors.IsPermissionDenied(set("Locked", "2026-01-15T00:00:00Z", true)))
	assertEqual(t, true, cerrors.IsPermissionDenied(set("Unlocked", "2026-03-01T00:00:00Z", true)))
	requireNoError(t, set("Locked", "2026-03-01T00:00:00Z", false))

	clock.Advance(90 * 24 * time.Hour)
	requireNoError(t, m.DeleteObject(ctx, "bkt", "k"))
}

// 20k put+delete pairs must not rescan the soft-deleted set: the quadratic
// version took minutes. The bound is generous for -race and loaded CI.
func TestSoftDeleteChurnIsNotQuadratic(t *testing.T) {
	const pairs = 20000

	ctx := context.Background()
	m := New(config.NewOptions())
	requireNoError(t, m.CreateBucket(ctx, "bkt"))

	start := time.Now()

	for i := range pairs {
		key := "k" + strconv.Itoa(i%100)
		requireNoError(t, m.PutObject(ctx, "bkt", key, []byte("x"), "text/plain", nil))
		requireNoError(t, m.DeleteObject(ctx, "bkt", key))
	}

	if took := time.Since(start); took > 15*time.Second {
		t.Fatalf("%d put+delete took %v", pairs, took)
	}
}

func TestCopyObjectKeepsKeyComponentsAndDefaultHold(t *testing.T) {
	ctx := context.Background()
	m := New(config.NewOptions())
	requireNoError(t, m.CreateBucket(ctx, "bkt"))
	_, err := m.PutObjectGCS(ctx, "bkt", "a", []byte("x"), "text/plain", nil,
		&driver.GCSObjectAttrs{CustomerKeySHA256: "sha"}, driver.GCSPrecondition{})
	requireNoError(t, err)
	_, err = m.ComposeWithAttrsGCS(ctx, "bkt", "c", []driver.GCSComposeSource{{Key: "a"}, {Key: "a"}},
		"", nil, &driver.GCSObjectAttrs{CustomerKeySHA256: "sha"}, driver.GCSPrecondition{})
	requireNoError(t, err)
	requireNoError(t, m.SetBucketDefaultHoldGCS(ctx, "bkt", true))
	requireNoError(t, m.CopyObject(ctx, "bkt", "copy", driver.CopySource{Bucket: "bkt", Key: "c"}))

	info, err := m.HeadObject(ctx, "bkt", "copy")
	requireNoError(t, err)
	assertEqual(t, "sha", info.CustomerKeySHA256)
	assertEqual(t, 2, info.ComponentCount)
	assertEqual(t, true, info.EventBasedHold)
}

func TestNoEngineReadWhenNothingIsRetained(t *testing.T) {
	ctx := context.Background()
	eng := newFakeStorageEngine()
	m := New(config.NewOptions(config.WithStorageEngine(eng)))
	requireNoError(t, m.CreateBucket(ctx, "bkt"))
	requireNoError(t, m.SetBucketSoftDeletePolicyGCS(ctx, "bkt", 0))
	requireNoError(t, m.PutObject(ctx, "bkt", "k", []byte("one"), "text/plain", nil))

	gets := &countingEngine{StorageEngine: eng}
	m.opts.StorageEngine = gets

	requireNoError(t, m.PutObject(ctx, "bkt", "k", []byte("two"), "text/plain", nil))
	requireNoError(t, m.DeleteObject(ctx, "bkt", "k"))
	assertEqual(t, 0, gets.gets)
}

type countingEngine struct {
	config.StorageEngine
	gets int
}

func (c *countingEngine) Get(ctx context.Context, ref config.StorageRef) (config.StorageObject, error) {
	c.gets++

	return c.StorageEngine.Get(ctx, ref)
}

func requireNoError(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func assertEqual[T comparable](t *testing.T, want, got T) {
	t.Helper()

	if want != got {
		t.Errorf("got %v, want %v", got, want)
	}
}
