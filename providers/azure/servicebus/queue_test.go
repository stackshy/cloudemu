package servicebus

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

func TestNamespaceQueueSettings(t *testing.T) {
	ctx := context.Background()
	m, clk := newTestMock()
	putNamespace(t, m, "Standard")

	q, err := m.PutNamespaceQueue(ctx, testNS, "q", &driver.AzureQueueSettings{})
	require.NoError(t, err)
	assert.Equal(t, driver.AzureQueueSettings{
		Status: "Active", MaxSizeInMegabytes: 1024, MaxDeliveryCount: 10, MaxMessageSizeInKilobytes: 256, LockDuration: "PT1M",
		DefaultMessageTimeToLive: maxTimeToLive, AutoDeleteOnIdle: maxTimeToLive, DuplicateDetectionHistoryTimeWindow: "PT10M",
		EnableBatchedOperations: ptrOf(true),
	}, q.Settings)

	for range 3 {
		_, err = m.SendMessage(ctx, driver.SendMessageInput{QueueURL: q.URL, Body: "m"})
		require.NoError(t, err)
	}

	_, err = m.SendMessage(ctx, driver.SendMessageInput{QueueURL: q.URL, Body: "later", ScheduledEnqueueTime: clk.Now().Add(time.Hour)})
	require.NoError(t, err)

	// One delivery, then a limit of one: the message is dead-lettered on its
	// next delivery attempt, and the update keeps the queue's messages.
	_, err = m.ReceiveMessages(ctx, driver.ReceiveMessageInput{QueueURL: q.URL, MaxMessages: 1})
	require.NoError(t, err)

	created := q.CreatedAt

	clk.Advance(2 * time.Minute)

	_, err = m.PutNamespaceQueue(ctx, testNS, "q", &driver.AzureQueueSettings{MaxDeliveryCount: 1, LockDuration: "PT30S"})
	require.NoError(t, err)

	_, err = m.ReceiveMessages(ctx, driver.ReceiveMessageInput{QueueURL: q.URL, MaxMessages: 1})
	require.NoError(t, err)

	q, err = m.GetNamespaceQueue(ctx, testNS, "q")
	require.NoError(t, err)
	assert.Equal(t, created, q.CreatedAt)
	assert.Equal(t, clk.Now(), q.UpdatedAt)
	assert.Equal(t, driver.AzureMessageCounts{Active: 2, DeadLetter: 1, Scheduled: 1}, q.Counts)

	ep, ok := m.ResolveQueue("", "q")
	require.True(t, ok)
	assert.Equal(t, driver.AzureEntityEndpoint{
		URL: q.URL, DeadLetterURL: q.DeadLetterURL, LockSeconds: 30, MaxMessageSizeKB: 256,
	}, ep)

	_, ok = m.ResolveQueue("other-ns", "q")
	assert.False(t, ok)
}

func TestNamespaceQueueRejectsBadSettings(t *testing.T) {
	ctx := context.Background()

	for _, tt := range []struct {
		name, sku string
		existing  *driver.AzureQueueSettings
		in        driver.AzureQueueSettings
	}{
		{name: "basic sessions", sku: "Basic", in: driver.AzureQueueSettings{RequiresSession: true}},
		{name: "basic ttl", sku: "Basic", in: driver.AzureQueueSettings{DefaultMessageTimeToLive: "P15D"}},
		{name: "standard message size", sku: "Standard", in: driver.AzureQueueSettings{MaxMessageSizeInKilobytes: 1024}},
		{name: "premium message size", sku: "Premium", in: driver.AzureQueueSettings{MaxMessageSizeInKilobytes: 256}},
		{name: "status", sku: "Standard", in: driver.AzureQueueSettings{Status: "Paused"}},
		{name: "delivery count", sku: "Standard", in: driver.AzureQueueSettings{MaxDeliveryCount: -1}},
		{name: "lock duration", sku: "Standard", in: driver.AzureQueueSettings{LockDuration: "PT10M"}},
		{name: "idle", sku: "Standard", in: driver.AzureQueueSettings{AutoDeleteOnIdle: "PT1M"}},
		{name: "sessions are fixed", sku: "Standard", existing: &driver.AzureQueueSettings{RequiresSession: true}},
		{name: "duplicate detection is fixed", sku: "Standard", existing: &driver.AzureQueueSettings{},
			in: driver.AzureQueueSettings{RequiresDuplicateDetection: true}},
	} {
		m, _ := newTestMock()
		putNamespace(t, m, tt.sku)

		if tt.existing != nil {
			_, err := m.PutNamespaceQueue(ctx, testNS, "q", tt.existing)
			require.NoError(t, err, tt.name)
		}

		_, err := m.PutNamespaceQueue(ctx, testNS, "q", &tt.in)
		assert.True(t, cerrors.IsInvalidArgument(err), "%s: %v", tt.name, err)

		queues, err := m.ListNamespaceQueues(ctx, testNS)
		require.NoError(t, err)
		assert.Equal(t, tt.existing != nil, len(queues) == 1, "%s: a rejected queue is not stored", tt.name)
	}
}

// TestNamespaceQueueStoreNameTaken checks a queue whose message store cannot be
// made leaves nothing behind.
func TestNamespaceQueueStoreNameTaken(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	putNamespace(t, m, "Standard")

	_, err := m.CreateQueue(ctx, driver.QueueConfig{Name: testNS.Name + "/q"})
	require.NoError(t, err)

	_, err = m.PutNamespaceQueue(ctx, testNS, "q", &driver.AzureQueueSettings{})
	assert.True(t, cerrors.IsAlreadyExists(err), "%v", err)

	stores, err := m.ListQueues(ctx, "")
	require.NoError(t, err)
	assert.Len(t, stores, 1)

	_, err = m.GetNamespaceQueue(ctx, testNS, "q")
	assert.True(t, cerrors.IsNotFound(err), "%v", err)
}

func TestDataPlaneRefusals(t *testing.T) {
	m, _ := newTestMock()

	_, err := m.ResolveSessionEntity("", "ghost", "")
	assert.True(t, cerrors.IsNotFound(err))
	assert.Equal(t, "entity not found: ghost", cerrors.Message(err))

	err = m.CheckTopicReceive()
	assert.Equal(t, "InvalidOperation", cerrors.ReasonOf(err))
	assert.Equal(t, "cannot receive directly from a topic; address a topic subscription", cerrors.Message(err))

	err = m.CheckDisasterRecoveryConfig(context.Background(), driver.AzureNamespaceRef{}, "dr")
	assert.True(t, cerrors.IsNotFound(err))
	assert.Equal(t, "disaster recovery config not found: dr", cerrors.Message(err))
}
