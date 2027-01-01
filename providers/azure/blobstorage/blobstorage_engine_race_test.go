package blobstorage

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// once runs fn, when set, the first time it is asked to.
type once struct{ fn func() }

func (o *once) run() {
	if fn := o.fn; fn != nil {
		o.fn = nil
		fn()
	}
}

type hookClock struct {
	config.RealClock
	once
}

func (c *hookClock) Now() time.Time {
	c.run()

	return c.RealClock.Now()
}

type hookEngine struct {
	*enginetest.Storage
	once
}

func (e *hookEngine) Copy(ctx context.Context, dst, src config.StorageRef) error {
	e.run()

	return e.Storage.Copy(ctx, dst, src)
}

func newHookedMock(t *testing.T) (*Mock, *hookClock, *hookEngine) {
	t.Helper()

	clock, engine := &hookClock{}, &hookEngine{Storage: new(enginetest.Recorder).Storage()}
	m := New(config.NewOptions(config.WithStorageEngine(engine), config.WithClock(clock)))
	require.NoError(t, m.CreateBucket(t.Context(), "files"))

	return m, clock, engine
}

func putText(t *testing.T, m *Mock, text string) {
	t.Helper()

	if err := m.PutObject(context.Background(), "files", "a", []byte(text), "text/plain", nil); err != nil {
		t.Error(err)
	}
}

// TestSnapshotDuringOverwrite: an overwrite while a snapshot is made does not
// take the bytes of the snapshot away.
func TestSnapshotDuringOverwrite(t *testing.T) {
	m, clock, _ := newHookedMock(t)
	putText(t, m, "old")

	clock.fn = func() { putText(t, m, "new") }

	id, _, err := m.CreateBlobSnapshot(t.Context(), "files", "a")
	require.NoError(t, err)

	_, err = m.GetBlobSnapshot(t.Context(), "files", "a", id)
	require.NoError(t, err)
}

// TestCopyDuringOverwrite: a copy whose source is overwritten meanwhile copies
// the new content.
func TestCopyDuringOverwrite(t *testing.T) {
	m, _, engine := newHookedMock(t)
	putText(t, m, "old")

	engine.fn = func() { putText(t, m, "newer") }

	require.NoError(t, m.CopyObject(t.Context(), "files", "b", driver.CopySource{Bucket: "files", Key: "a"}))

	got, err := m.GetObject(t.Context(), "files", "b")
	require.NoError(t, err)
	require.Equal(t, "newer", string(got.Data))
	require.Equal(t, int64(len("newer")), got.Info.Size)
}

// TestConcurrentOverwritesLeaveNoBytes: overwrites and snapshots of one blob at
// the same time keep the snapshots readable, and once all is deleted no bytes
// stay in the engine.
func TestConcurrentOverwritesLeaveNoBytes(t *testing.T) {
	const rounds, writers = 100, 8

	ctx := t.Context()
	m, _, engine := newHookedMock(t)
	putText(t, m, "first")

	for i := range rounds {
		var wg sync.WaitGroup

		for j := range writers {
			wg.Go(func() { putText(t, m, fmt.Sprint(i, j)) })
		}

		id, _, err := m.CreateBlobSnapshot(ctx, "files", "a")
		require.NoError(t, err)
		wg.Wait()

		_, err = m.GetBlobSnapshot(ctx, "files", "a", id)
		require.NoError(t, err)
	}

	require.NoError(t, m.ForceDeleteContainer(ctx, "files"))
	require.Empty(t, engine.Refs())
}
