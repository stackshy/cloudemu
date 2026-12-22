package gcs

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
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
	raw, err := m.Snapshot(ctx, true)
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
