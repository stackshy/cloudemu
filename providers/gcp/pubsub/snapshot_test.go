package pubsub

import (
	"bytes"
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSnapshotRestoreRoundTrip proves the Pub/Sub mock serializes its entire
// state and restores it into a fresh mock identity-preservingly.
func TestSnapshotRestoreRoundTrip(t *testing.T) {
	ctx := context.Background()

	src, _ := newTestMock()

	q, err := src.CreateQueue(ctx, driver.QueueConfig{Name: "events"})
	require.NoError(t, err)
	url := q.URL

	for _, body := range []string{"m1", "m2", "m3"} {
		_, err := src.SendMessage(ctx, driver.SendMessageInput{QueueURL: url, Body: body})
		require.NoError(t, err)
	}

	data, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	require.NoError(t, err)

	dst, _ := newTestMock()
	require.NoError(t, dst.Restore(ctx, data))

	data2, err := snapshottest.Take(ctx, dst, snapshot.Options{IncludeBodies: true})
	require.NoError(t, err)

	if !bytes.Equal(data.State, data2.State) {
		t.Fatalf("snapshot not stable across restore:\n first=%s\nsecond=%s", data.State, data2.State)
	}

	info, err := dst.GetQueueInfo(ctx, url)
	require.NoError(t, err)
	require.NotNil(t, info)
	assert.Equal(t, url, info.URL)

	msgs, err := dst.ReceiveMessages(ctx, driver.ReceiveMessageInput{QueueURL: url, MaxMessages: 10})
	require.NoError(t, err)
	assert.Len(t, msgs, 3)
}

// TestSnapshotEmpty confirms a fresh mock snapshots and restores without error.
func TestSnapshotEmpty(t *testing.T) {
	ctx := context.Background()

	src, _ := newTestMock()

	data, err := snapshottest.Take(ctx, src, snapshot.Options{})
	require.NoError(t, err)

	dst, _ := newTestMock()
	require.NoError(t, dst.Restore(ctx, data))

	data2, err := snapshottest.Take(ctx, dst, snapshot.Options{})
	require.NoError(t, err)

	assert.True(t, bytes.Equal(data.State, data2.State))
}
