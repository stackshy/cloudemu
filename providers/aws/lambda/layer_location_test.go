package lambda

import (
	"bytes"
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

func newClockMock() (*Mock, *config.FakeClock) {
	fc := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))

	return New(config.NewOptions(config.WithClock(fc), config.WithRegion("us-east-1"))), fc
}

// TestLayerLocationExpires follows a link up to and past its 10 minutes, and
// checks that a new read signs a new one.
func TestLayerLocationExpires(t *testing.T) {
	ctx := context.Background()
	m, fc := newClockMock()
	content := zipOf(t, "python/one.py")

	lv, err := m.PublishLayerVersion(ctx, driver.LayerConfig{Name: "one", Content: content})
	requireNoError(t, err)

	fc.Advance(10 * time.Minute)

	got, err := m.OpenLayerLocation(ctx, lv.Location)
	requireNoError(t, err)

	if !bytes.Equal(got, content) {
		t.Fatalf("the link gives %d bytes that differ from the %d published", len(got), len(content))
	}

	got[0] = 'Y' // callers get a copy

	fc.Advance(time.Second)

	_, err = m.OpenLayerLocation(ctx, lv.Location)
	assertEqual(t, cerrors.PermissionDenied, cerrors.GetCode(err))
	assertEqual(t, driver.ReasonLocationExpired, cerrors.ReasonOf(err))
	assertEqual(t, "Request has expired", cerrors.Message(err))

	fresh, err := m.GetLayerVersion(ctx, "one", 1)
	requireNoError(t, err)

	got, err = m.OpenLayerLocation(ctx, fresh.Location)
	requireNoError(t, err)

	if !bytes.Equal(got, content) {
		t.Fatal("a caller's write reached the stored content")
	}
}

// TestLayerLocationAltered changes each part of a link; every one is signed.
func TestLayerLocationAltered(t *testing.T) {
	ctx := context.Background()
	m, _ := newClockMock()

	for range 2 {
		publishLayer(t, m, "one", "python/one.py")
	}

	publishLayer(t, m, "two", "python/two.py")

	lv, err := m.GetLayerVersion(ctx, "one", 1)
	requireNoError(t, err)

	for name, alter := range map[string]func(*driver.LayerLocation){
		"account":      func(l *driver.LayerLocation) { l.AccountID = "999999999999" },
		"region":       func(l *driver.LayerLocation) { l.Region = "eu-west-1" },
		"layer":        func(l *driver.LayerLocation) { l.Name = "two" },
		"version":      func(l *driver.LayerLocation) { l.Version = 2 },
		"signing time": func(l *driver.LayerLocation) { l.SignedAt = l.SignedAt.Add(time.Hour) },
		"expiry":       func(l *driver.LayerLocation) { l.Expires = 24 * time.Hour },
		"signature":    func(l *driver.LayerLocation) { l.Signature = "" },
	} {
		loc := lv.Location
		alter(&loc)

		if _, err := m.OpenLayerLocation(ctx, loc); cerrors.ReasonOf(err) != driver.ReasonLocationSignature {
			t.Errorf("link with another %s: %v, want %s", name, err, driver.ReasonLocationSignature)
		}
	}
}

// TestLayerLocationGone checks a link whose version was deleted, a link signed
// before a restore, and a version whose zip the snapshot did not hold.
func TestLayerLocationGone(t *testing.T) {
	ctx := context.Background()
	m, _ := newClockMock()
	publishLayer(t, m, "one", "python/one.py")

	lv, err := m.GetLayerVersion(ctx, "one", 1)
	requireNoError(t, err)

	seg, err := snapshottest.Take(ctx, m, snapshot.Options{})
	requireNoError(t, err)

	restored, _ := newClockMock()
	requireNoError(t, restored.Restore(ctx, seg))

	_, err = restored.OpenLayerLocation(ctx, lv.Location)
	assertEqual(t, driver.ReasonLocationSignature, cerrors.ReasonOf(err))

	bare, err := restored.GetLayerVersion(ctx, "one", 1)
	requireNoError(t, err)

	_, err = restored.OpenLayerLocation(ctx, bare.Location)
	assertEqual(t, true, cerrors.IsNotFound(err))

	requireNoError(t, m.DeleteLayerVersion(ctx, "one", 1))

	_, err = m.OpenLayerLocation(ctx, lv.Location)
	assertEqual(t, true, cerrors.IsNotFound(err))
}

// TestLayerLocationConcurrent signs and opens links while versions come and
// go. It is for -race.
func TestLayerLocationConcurrent(t *testing.T) {
	ctx := context.Background()
	m, _ := newClockMock()
	content := zipOf(t, "python/one.py")

	var wg sync.WaitGroup

	for range 4 {
		wg.Go(func() {
			for range 25 {
				lv, err := m.PublishLayerVersion(ctx, driver.LayerConfig{Name: "one", Content: content})
				if err != nil {
					t.Error(err)
					return
				}

				if got, err := m.OpenLayerLocation(ctx, lv.Location); err != nil || !bytes.Equal(got, content) {
					t.Errorf("version %d: %d bytes, %v", lv.Version, len(got), err)
				}

				if err := m.DeleteLayerVersion(ctx, "one", lv.Version); err != nil {
					t.Error(err)
				}
			}
		})
	}

	wg.Wait()
}
