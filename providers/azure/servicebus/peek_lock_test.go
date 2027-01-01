package servicebus

import (
	"context"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// createEntity creates a queue and its dead-letter store the way the Service
// Bus handler does.
func createEntity(t *testing.T, m *Mock, cfg driver.QueueConfig, maxDelivery int) (url, dlqURL string) {
	t.Helper()

	dlq, err := m.CreateQueue(context.Background(), driver.QueueConfig{Name: cfg.Name + "/$DeadLetterQueue"})
	require.NoError(t, err)

	cfg.DeadLetterQueue = &driver.DeadLetterConfig{TargetQueueURL: dlq.URL, MaxReceiveCount: maxDelivery}

	q, err := m.CreateQueue(context.Background(), cfg)
	require.NoError(t, err)

	return q.URL, dlq.URL
}

func receiveOne(t *testing.T, m *Mock, url string, lockSecs int) driver.Message {
	t.Helper()

	msgs, err := m.ReceiveMessages(context.Background(),
		driver.ReceiveMessageInput{QueueURL: url, MaxMessages: 1, VisibilityTimeout: lockSecs})
	require.NoError(t, err)
	require.Len(t, msgs, 1)

	return msgs[0]
}

// TestLockedMessageOutlivesTTL checks another receiver's call does not drop a
// message whose TTL ran out while it was locked, and that expiry takes effect
// once the lock is released.
func TestLockedMessageOutlivesTTL(t *testing.T) {
	ctx := context.Background()
	m, clk := newTestMock()
	url, dlqURL := createEntity(t, m, driver.QueueConfig{Name: "q", DeadLetterOnExpiration: true}, 5)

	ttl := 10
	for range 2 {
		_, err := m.SendMessage(ctx, driver.SendMessageInput{QueueURL: url, Body: "x", MessageTTLSeconds: &ttl})
		require.NoError(t, err)
	}

	first, second := receiveOne(t, m, url, 60), receiveOne(t, m, url, 60)

	clk.Advance(20 * time.Second)

	msgs, err := m.ReceiveMessages(ctx, driver.ReceiveMessageInput{QueueURL: url, MaxMessages: 1})
	require.NoError(t, err)
	assert.Empty(t, msgs)

	require.NoError(t, m.DeleteMessage(ctx, url, first.ReceiptHandle), "the lock holder can still complete")
	require.NoError(t, m.ChangeVisibility(ctx, url, second.ReceiptHandle, 0))

	assert.Equal(t, ReasonTTLExpired, receiveOne(t, m, dlqURL, 60).Attributes[AttrDeadLetterReason])
}

// TestDeadLetterStoreAfterRestore checks a restored dead-letter store still
// refuses expired locks and still collects from its source.
func TestDeadLetterStoreAfterRestore(t *testing.T) {
	ctx := context.Background()
	src, clk := newTestMock()
	url, dlqURL := createEntity(t, src, driver.QueueConfig{Name: "q"}, 1)

	_, err := src.SendMessage(ctx, driver.SendMessageInput{QueueURL: url, Body: "x"})
	require.NoError(t, err)

	receiveOne(t, src, url, 1)

	data, err := snapshottest.Take(ctx, src, snapshot.Options{})
	require.NoError(t, err)

	m, dstClk := newTestMock()
	dstClk.Set(clk.Now().Add(2 * time.Second))
	require.NoError(t, m.Restore(ctx, data))

	dead := receiveOne(t, m, dlqURL, 10)

	dstClk.Advance(11 * time.Second)
	require.Error(t, m.DeleteMessage(ctx, dlqURL, dead.ReceiptHandle))
}

// TestPopReceiptOutlivesVisibility checks a store with no dead-letter queue, as
// Queue Storage uses, keeps a pop receipt valid until the next dequeue.
func TestPopReceiptOutlivesVisibility(t *testing.T) {
	ctx := context.Background()
	m, clk := newTestMock()
	url := createStdQueue(t, m)

	_, err := m.SendMessage(ctx, driver.SendMessageInput{QueueURL: url, Body: "x"})
	require.NoError(t, err)

	msg := receiveOne(t, m, url, 1)

	clk.Advance(time.Minute)
	require.NoError(t, m.DeleteMessage(ctx, url, msg.ReceiptHandle))
}

// TestOversizedTTLNeverExpires checks a TTL or delay too long for a Duration
// does not wrap into the past.
func TestOversizedTTLNeverExpires(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	url := createStdQueue(t, m)

	ttl := 922337203685
	_, err := m.SendMessage(ctx, driver.SendMessageInput{QueueURL: url, Body: "x", MessageTTLSeconds: &ttl})
	require.NoError(t, err)

	assert.True(t, receiveOne(t, m, url, 30).ExpiresAt.IsZero())

	_, err = m.SendMessage(ctx, driver.SendMessageInput{QueueURL: url, Body: "later", DelaySeconds: ttl})
	require.NoError(t, err)

	msgs, err := m.ReceiveMessages(ctx, driver.ReceiveMessageInput{QueueURL: url, MaxMessages: 1})
	require.NoError(t, err)
	assert.Empty(t, msgs, "a very long delay is not in the past")
}

// TestSnapshotDuringTraffic takes snapshots while messages are sent, received
// and completed on a queue with duplicate detection. It relies on
// the race detector.
func TestSnapshotDuringTraffic(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	url, _ := createEntity(t, m, driver.QueueConfig{Name: "q", RequiresDuplicateDetection: true}, 5)

	const rounds = 300

	var wg sync.WaitGroup

	run := func(step func(i int) error) {
		wg.Add(1)

		go func() {
			defer wg.Done()

			for i := range rounds {
				if err := step(i); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}

	run(func(i int) error {
		_, err := m.SendMessage(ctx, driver.SendMessageInput{
			QueueURL: url, Body: "x", SystemProperties: map[string]string{"MessageId": strconv.Itoa(i)},
		})

		return err
	})
	run(func(int) error {
		msgs, err := m.ReceiveMessages(ctx, driver.ReceiveMessageInput{QueueURL: url, MaxMessages: 1})
		if err != nil || len(msgs) == 0 {
			return err
		}

		return m.DeleteMessage(ctx, url, msgs[0].ReceiptHandle)
	})
	run(func(int) error {
		_, err := snapshottest.Take(ctx, m, snapshot.Options{})
		return err
	})
	run(func(i int) error {
		return m.SetQueueAttributes(ctx, url, map[string]int{"MaxDeliveryCount": 5 + i%2})
	})

	wg.Wait()
}
