package pubsub

import (
	"bytes"
	"context"
	"strconv"
	"sync"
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

// TestSnapshotDuringSend takes snapshots while FIFO sends and receives change
// the queue. Run it with -race.
func TestSnapshotDuringSend(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	q, err := m.CreateQueue(ctx, driver.QueueConfig{Name: "events.fifo", FIFO: true})
	require.NoError(t, err)

	var wg sync.WaitGroup

	wg.Go(func() {
		for i := range 200 {
			_, err := m.SendMessage(ctx, driver.SendMessageInput{
				QueueURL: q.URL, Body: "x", GroupID: "g" + strconv.Itoa(i), DeduplicationID: strconv.Itoa(i),
			})
			assert.NoError(t, err)

			_, err = m.ReceiveMessages(ctx, driver.ReceiveMessageInput{QueueURL: q.URL, MaxMessages: 1})
			assert.NoError(t, err)
		}
	})

	for range 50 {
		_, err := snapshottest.Take(ctx, m, snapshot.Options{IncludeBodies: true})
		assert.NoError(t, err)
	}

	wg.Wait()
}

// TestSnapshotRestoreTopicUnsetFields: a topic made without a storage policy
// has none after a restore either.
func TestSnapshotRestoreTopicUnsetFields(t *testing.T) {
	src, _ := newTestMock()
	dst, _ := newTestMock()

	_, err := src.CreateTopic(t.Context(), "plain", &driver.PubSubTopicSettings{MessageRetentionDuration: "600s"})
	require.NoError(t, err)

	want, err := src.GetTopic(t.Context(), "plain")
	require.NoError(t, err)

	data, err := snapshottest.Take(t.Context(), src, snapshot.Options{})
	require.NoError(t, err)
	require.NoError(t, dst.Restore(t.Context(), data))

	got, err := dst.GetTopic(t.Context(), "plain")
	require.NoError(t, err)
	assert.Equal(t, want, got)
	assert.Nil(t, got.Settings.MessageStoragePolicy)
}

// TestSnapshotRestoreSchemasAndDeletedTopic saves and restores deleted schema
// revisions, a schema's policy and the snapshot of a deleted topic.
func TestSnapshotRestoreSchemasAndDeletedTopic(t *testing.T) {
	ctx := context.Background()
	src, _ := newTestMock()

	first, err := src.CreateSchema(ctx, "order", avroDef(`"int"`))
	require.NoError(t, err)
	_, err = src.CommitSchema(ctx, "order", avroDef(`"string"`))
	require.NoError(t, err)
	_, err = src.DeleteSchemaRevision(ctx, "order@"+first.RevisionID, "")
	require.NoError(t, err)
	policy, err := src.SetSchemaIAMPolicy(ctx, "order", &driver.PubSubIAMPolicy{
		Bindings: []driver.PubSubIAMBinding{{Role: "roles/pubsub.viewer", Members: []string{"allUsers"}}},
	})
	require.NoError(t, err)

	addTopic(t, src, "orders")
	addSub(t, src, "worker", driver.PubSubSubscriptionSettings{Topic: "orders"})
	_, err = src.CreateSnapshot(ctx, "keep", "worker", nil)
	require.NoError(t, err)
	require.NoError(t, src.DeleteTopic(ctx, "orders"))

	data, err := snapshottest.Take(ctx, src, snapshot.Options{})
	require.NoError(t, err)

	dst, _ := newTestMock()
	require.NoError(t, dst.Restore(ctx, data))

	assert.Equal(t, src.schemas.All(), dst.schemas.All())

	got, err := dst.GetSchemaIAMPolicy(ctx, "order")
	require.NoError(t, err)
	assert.Equal(t, policy, got)

	addTopic(t, dst, "orders")
	listed, err := dst.ListTopicSnapshots(ctx, "orders")
	require.NoError(t, err)
	assert.Empty(t, listed, "the snapshot belongs to the deleted topic")
}
