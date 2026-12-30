package servicebus

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSequenceNumberAndEnqueueTime checks each message gets the next
// entity-scoped SequenceNumber, that the counter survives a snapshot, and that
// EnqueuedAt and LockedUntil come back on receive.
func TestSequenceNumberAndEnqueueTime(t *testing.T) {
	ctx := context.Background()
	m, clk := newTestMock()
	url := createStdQueue(t, m)

	for _, body := range []string{"a", "b"} {
		_, err := m.SendMessage(ctx, driver.SendMessageInput{QueueURL: url, Body: body})
		require.NoError(t, err)
	}

	data, err := snapshottest.Take(ctx, m, snapshot.Options{})
	require.NoError(t, err)

	restored, _ := newTestMock()
	require.NoError(t, restored.Restore(ctx, data))

	_, err = restored.SendMessage(ctx, driver.SendMessageInput{QueueURL: url, Body: "c"})
	require.NoError(t, err)

	msgs, err := restored.ReceiveMessages(ctx, driver.ReceiveMessageInput{QueueURL: url, MaxMessages: 3, VisibilityTimeout: 30})
	require.NoError(t, err)
	require.Len(t, msgs, 3)

	for i, want := range []string{"1", "2", "3"} {
		assert.Equal(t, want, msgs[i].SequenceNumber)
	}

	assert.Equal(t, clk.Now(), msgs[0].EnqueuedAt)
	assert.True(t, msgs[0].LockedUntil.After(clk.Now()), "LockedUntil must be in the future")
}

// TestDeadLetterReasonsAndScheduledCount checks the dead-letter reason a
// max-delivery move stamps and that a scheduled message is counted as delayed,
// not active.
func TestDeadLetterReasonsAndScheduledCount(t *testing.T) {
	ctx := context.Background()
	m, clk := newTestMock()

	dlq, err := m.CreateQueue(ctx, driver.QueueConfig{Name: "q/$DeadLetterQueue"})
	require.NoError(t, err)

	q, err := m.CreateQueue(ctx, driver.QueueConfig{
		Name:            "q",
		DeadLetterQueue: &driver.DeadLetterConfig{TargetQueueURL: dlq.URL, MaxReceiveCount: 1},
	})
	require.NoError(t, err)

	_, err = m.SendMessage(ctx, driver.SendMessageInput{QueueURL: q.URL, Body: "poison", Attributes: map[string]string{"k": "v"}})
	require.NoError(t, err)

	_, err = m.SendMessage(ctx, driver.SendMessageInput{QueueURL: q.URL, Body: "later", ScheduledEnqueueTime: clk.Now().Add(time.Hour)})
	require.NoError(t, err)

	attrs, err := m.GetQueueAttributes(ctx, q.URL)
	require.NoError(t, err)
	assert.Equal(t, 1, attrs.ApproximateDelayedCount)

	_, err = m.ReceiveMessages(ctx, driver.ReceiveMessageInput{QueueURL: q.URL, MaxMessages: 1, VisibilityTimeout: 1})
	require.NoError(t, err)

	clk.Advance(2 * time.Second)

	msgs, err := m.ReceiveMessages(ctx, driver.ReceiveMessageInput{QueueURL: q.URL, MaxMessages: 1})
	require.NoError(t, err)
	assert.Empty(t, msgs)

	dead, err := m.ReceiveMessages(ctx, driver.ReceiveMessageInput{QueueURL: dlq.URL, MaxMessages: 1})
	require.NoError(t, err)
	require.Len(t, dead, 1)

	assert.Equal(t, ReasonMaxDeliveryCountExceeded, dead[0].Attributes[AttrDeadLetterReason])
	assert.Equal(t, "Message could not be consumed after 1 delivery attempts.", dead[0].Attributes[AttrDeadLetterErrorDescription])
	assert.Equal(t, "v", dead[0].Attributes["k"])
	assert.Equal(t, "1", dead[0].SequenceNumber)
	assert.Equal(t, 2, dead[0].ReceiveCount)
}

// TestExpiredLockAndSweep checks an expired lock can no longer settle a
// message, and that reading the attributes moves an expired message to the
// dead-letter queue without waiting for a receive.
func TestExpiredLockAndSweep(t *testing.T) {
	ctx := context.Background()
	m, clk := newTestMock()

	dlq, err := m.CreateQueue(ctx, driver.QueueConfig{Name: "q/$DeadLetterQueue"})
	require.NoError(t, err)

	q, err := m.CreateQueue(ctx, driver.QueueConfig{
		Name:                   "q",
		DeadLetterQueue:        &driver.DeadLetterConfig{TargetQueueURL: dlq.URL, MaxReceiveCount: 5},
		DeadLetterOnExpiration: true,
	})
	require.NoError(t, err)

	ttl := 60
	_, err = m.SendMessage(ctx, driver.SendMessageInput{QueueURL: q.URL, Body: "x", MessageTTLSeconds: &ttl})
	require.NoError(t, err)

	msgs, err := m.ReceiveMessages(ctx, driver.ReceiveMessageInput{QueueURL: q.URL, MaxMessages: 1, VisibilityTimeout: 10})
	require.NoError(t, err)
	require.Len(t, msgs, 1)

	clk.Advance(11 * time.Second)

	require.Error(t, m.DeleteMessage(ctx, q.URL, msgs[0].ReceiptHandle))
	require.Error(t, m.ChangeVisibility(ctx, q.URL, msgs[0].ReceiptHandle, 30))

	clk.Advance(time.Minute)

	attrs, err := m.GetQueueAttributes(ctx, q.URL)
	require.NoError(t, err)
	assert.Zero(t, attrs.ApproximateMessageCount)

	dead, err := m.ReceiveMessages(ctx, driver.ReceiveMessageInput{QueueURL: dlq.URL, MaxMessages: 1})
	require.NoError(t, err)
	require.Len(t, dead, 1)
	assert.Equal(t, ReasonTTLExpired, dead[0].Attributes[AttrDeadLetterReason])
}
