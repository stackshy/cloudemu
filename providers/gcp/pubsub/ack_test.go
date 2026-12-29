package pubsub

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

func publish(m *Mock, topic string, msgs ...driver.PubSubMessage) {
	m.AppendMessages(testProject, topic, msgs)
}

func body(s string) driver.PubSubMessage { return driver.PubSubMessage{Data: s} }

// pull returns what the subscription hands out, by message body.
func pull(t *testing.T, m *Mock, sub string) map[string]driver.PubSubReceivedMessage {
	t.Helper()

	msgs, err := m.Pull(context.Background(), sub, 100)
	require.NoError(t, err)

	out := make(map[string]driver.PubSubReceivedMessage, len(msgs))
	for _, msg := range msgs {
		out[msg.Message.Data] = msg
	}

	return out
}

func ack(t *testing.T, m *Mock, sub string, ids ...string) {
	t.Helper()

	invalid, err := m.Acknowledge(context.Background(), sub, ids)
	require.NoError(t, err)
	require.Empty(t, invalid)
}

func TestAckDeadlineFollowsClock(t *testing.T) {
	ctx := context.Background()
	m, clk := newTestMock()

	addTopic(t, m, "orders")
	publish(m, "orders", body("before"))
	addSub(t, m, "worker", driver.PubSubSubscriptionSettings{Topic: "orders", AckDeadlineSeconds: 20})
	publish(m, "orders", body("a"), body("b"))

	first := pull(t, m, "worker")
	require.Len(t, first, 2, "a message from before the subscription is not delivered")
	assert.Empty(t, pull(t, m, "worker"), "leased messages wait")

	ack(t, m, "worker", first["a"].AckID)

	clk.Advance(21 * time.Second)

	again := pull(t, m, "worker")
	require.Len(t, again, 1)
	assert.NotEqual(t, first["b"].AckID, again["b"].AckID)

	invalid, err := m.ModifyAckDeadline(ctx, "worker", []string{again["b"].AckID}, 0)
	require.NoError(t, err)
	assert.Empty(t, invalid)
	assert.Len(t, pull(t, m, "worker"), 1, "a returned message is delivered at once")

	require.NoError(t, m.DetachSubscription(ctx, "worker"))

	_, err = m.Pull(ctx, "worker", 1)
	assert.True(t, cerrors.IsFailedPrecondition(err), "pull on a detached subscription: %v", err)
}

func TestAckExactlyOnceReportsLapsedIDs(t *testing.T) {
	ctx := context.Background()
	m, clk := newTestMock()

	addTopic(t, m, "orders")
	addSub(t, m, "worker", driver.PubSubSubscriptionSettings{Topic: "orders", EnableExactlyOnceDelivery: true})
	publish(m, "orders", body("a"))

	id := pull(t, m, "worker")["a"].AckID

	clk.Advance(11 * time.Second)

	invalid, err := m.Acknowledge(ctx, "worker", []string{id, "ack-unknown"})
	require.NoError(t, err)
	assert.Equal(t, []string{id, "ack-unknown"}, invalid)
	assert.Len(t, pull(t, m, "worker"), 1)
}

func TestAckOrderingAndFilter(t *testing.T) {
	m, _ := newTestMock()

	addTopic(t, m, "orders")
	addSub(t, m, "worker", driver.PubSubSubscriptionSettings{
		Topic: "orders", EnableMessageOrdering: true, Filter: `attributes.kind = "x"`,
	})

	x := map[string]string{"kind": "x"}
	publish(m, "orders",
		driver.PubSubMessage{Data: "k1", OrderingKey: "k", Attributes: x},
		driver.PubSubMessage{Data: "skip", Attributes: map[string]string{"kind": "y"}},
		driver.PubSubMessage{Data: "k2", OrderingKey: "k", Attributes: x})

	got := pull(t, m, "worker")
	require.Len(t, got, 1)
	require.Contains(t, got, "k1")

	ack(t, m, "worker", got["k1"].AckID)
	assert.Contains(t, pull(t, m, "worker"), "k2")
}

func TestAckDeadLetter(t *testing.T) {
	ctx := context.Background()
	m, clk := newTestMock()

	addTopic(t, m, "orders", "dead")
	addSub(t, m, "worker", driver.PubSubSubscriptionSettings{
		Topic: "orders", DeadLetterPolicy: &driver.PubSubDeadLetterPolicy{DeadLetterTopic: "dead", MaxDeliveryAttempts: 5},
	})
	addSub(t, m, "undertaker", driver.PubSubSubscriptionSettings{Topic: "dead"})
	publish(m, "orders", body("a"))

	for i := 1; i <= 5; i++ {
		got := pull(t, m, "worker")
		require.Equal(t, i, got["a"].DeliveryAttempt)

		clk.Advance(11 * time.Second)
	}

	assert.True(t, m.Tick(ctx, m.now()), "the lapsed lease moves the message without a pull")
	assert.False(t, m.Tick(ctx, m.now()))

	dead := pull(t, m, "undertaker")
	require.Len(t, dead, 1)
	assert.Equal(t, map[string]string{
		"CloudPubSubDeadLetterSourceDeliveryCount":       "5",
		"CloudPubSubDeadLetterSourceSubscription":        "worker",
		"CloudPubSubDeadLetterSourceSubscriptionProject": testProject,
		"CloudPubSubDeadLetterSourceTopicPublishTime":    "2025-01-01T00:00:00Z",
	}, dead["a"].Message.Attributes)
	assert.Empty(t, pull(t, m, "worker"))
}

// TestAckStateAfterRestore restores a snapshot into the mock that made it and
// into a new one. The cursor, the attempts and the filter are kept, and an ack
// id from before never names a message again.
func TestAckStateAfterRestore(t *testing.T) {
	ctx := context.Background()
	src, _ := newTestMock()

	addTopic(t, src, "orders")
	addSub(t, src, "worker", driver.PubSubSubscriptionSettings{
		Topic: "orders", Filter: `NOT attributes:skip`,
		DeadLetterPolicy: &driver.PubSubDeadLetterPolicy{DeadLetterTopic: "orders", MaxDeliveryAttempts: 9},
	})
	publish(src, "orders", body("done"), body("open"))

	before := pull(t, src, "worker")
	ack(t, src, "worker", before["done"].AckID)

	seg, err := snapshottest.Take(ctx, src, snapshot.Options{})
	require.NoError(t, err)

	publish(src, "orders", body("later"))

	later := pull(t, src, "worker")["later"].AckID
	require.NotEmpty(t, later)

	fresh, _ := newTestMock()

	for name, m := range map[string]*Mock{"same mock": src, "new mock": fresh} {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, m.Restore(ctx, seg))

			_, err := m.Acknowledge(ctx, "worker", []string{before["open"].AckID, later})
			require.NoError(t, err)

			publish(m, "orders", driver.PubSubMessage{Data: "no", Attributes: map[string]string{"skip": "1"}})

			got := pull(t, m, "worker")
			require.Len(t, got, 1)
			require.Contains(t, got, "open")
			assert.Equal(t, 2, got["open"].DeliveryAttempt)
			assert.NotContains(t, []string{before["open"].AckID, before["done"].AckID, later}, got["open"].AckID)
		})
	}
}

// TestDeadLetterAfterRestore returns a message until one attempt is left and
// lets the last one fail in a mock restored from the snapshot, which has no
// handler attached.
func TestDeadLetterAfterRestore(t *testing.T) {
	ctx := context.Background()
	src, _ := newTestMock()
	order := map[string]string{"kind": "order"}

	addTopic(t, src, "orders", "dead")
	addSub(t, src, "worker", driver.PubSubSubscriptionSettings{
		Topic: "orders", Filter: `attributes.kind = "order"`,
		DeadLetterPolicy: &driver.PubSubDeadLetterPolicy{DeadLetterTopic: "dead", MaxDeliveryAttempts: 5},
	})
	addSub(t, src, "undertaker", driver.PubSubSubscriptionSettings{Topic: "dead"})
	publish(src, "orders", body("refund"), driver.PubSubMessage{Data: "poison", Attributes: order})

	nack := func(m *Mock, attempt int) {
		t.Helper()

		got := pull(t, m, "worker")
		require.Len(t, got, 1, "the filter leaves the refund out")
		require.Equal(t, attempt, got["poison"].DeliveryAttempt)

		_, err := m.ModifyAckDeadline(ctx, "worker", []string{got["poison"].AckID}, 0)
		require.NoError(t, err)
	}

	for attempt := 1; attempt < 5; attempt++ {
		nack(src, attempt)
	}

	seg, err := snapshottest.Take(ctx, src, snapshot.Options{})
	require.NoError(t, err)

	dst, _ := newTestMock()
	require.NoError(t, dst.Restore(ctx, seg))

	nack(dst, 5)

	dead := pull(t, dst, "undertaker")
	require.Len(t, dead, 1)
	assert.Equal(t, "5", dead["poison"].Message.Attributes["CloudPubSubDeadLetterSourceDeliveryCount"])

	publish(dst, "orders", body("refund"), driver.PubSubMessage{Data: "next", Attributes: order})

	got := pull(t, dst, "worker")
	assert.Len(t, got, 1)
	assert.Contains(t, got, "next")
}

func TestTrimForgetsCursorEntries(t *testing.T) {
	m, _ := newTestMock()

	addTopic(t, m, "orders")
	addSub(t, m, "worker", driver.PubSubSubscriptionSettings{Topic: "orders"})

	for i := range 50 {
		publish(m, "orders", body(strconv.Itoa(i)))
	}

	for _, msg := range pull(t, m, "worker") {
		ack(t, m, "worker", msg.AckID)
	}

	m.TrimTopicLog(testProject, "orders", m.NeededFrom(testProject, "orders"))

	log, sub := m.TopicLog(testProject, "orders"), m.subs.byKey["test-project/worker"]
	require.NotNil(t, sub)
	assert.Equal(t, 50, log.Base)
	assert.Empty(t, log.Messages)
	assert.Empty(t, sub.Acked)
	assert.Empty(t, sub.DeliveryAttempts)
}

func TestSeekSubscription(t *testing.T) {
	m, clk := newTestMock()

	addTopic(t, m, "orders")
	addSub(t, m, "worker", driver.PubSubSubscriptionSettings{Topic: "orders", RetainAckedMessages: true})
	publish(m, "orders", body("a"))

	start, err := m.SubscriptionCursor(testProject, "worker")
	require.NoError(t, err)

	clk.Advance(time.Minute)
	ack(t, m, "worker", pull(t, m, "worker")["a"].AckID)

	require.NoError(t, m.SeekSubscription(testProject, "worker", start.Acked))
	ack(t, m, "worker", pull(t, m, "worker")["a"].AckID)

	require.NoError(t, m.SeekSubscriptionToTime(testProject, "worker", m.now().Add(-time.Hour)))
	assert.Contains(t, pull(t, m, "worker"), "a")

	require.NoError(t, m.SeekSubscriptionToTime(testProject, "worker", m.now()))
	assert.Empty(t, pull(t, m, "worker"))
}

func TestTriggerLeases(t *testing.T) {
	ctx := context.Background()
	m, clk := newTestMock()

	addTopic(t, m, "orders")
	require.NoError(t, m.AddTriggerSubscription("events", "orders", "trigger-a"))
	publish(m, "orders", body("a"))

	subs := m.TriggerSubscriptions()
	require.Len(t, subs, 1)

	leaseOne := func() driver.PubSubTriggerLease {
		leases, _ := m.LeaseTriggerMessages(subs[0].Project, subs[0].Name, m.now(), 10)
		require.Len(t, leases, 1)

		return leases[0]
	}

	old := leaseOne()
	m.ReleaseTriggerLeases()

	next := leaseOne()

	_, pending := m.SettleTriggerDelivery(ctx, old, true)
	assert.False(t, pending, "a released lease settles nothing")

	d, ok := m.TriggerDelivery(next)
	require.True(t, ok)
	assert.Equal(t, "trigger-a", d.Trigger)

	retryAt, pending := m.SettleTriggerDelivery(ctx, next, false)
	assert.True(t, pending)
	assert.Equal(t, m.now().Add(10*time.Second), retryAt)

	none, wakeAt := m.LeaseTriggerMessages(subs[0].Project, subs[0].Name, m.now(), 10)
	assert.Empty(t, none)
	assert.Equal(t, retryAt, wakeAt)

	clk.Advance(10 * time.Second)

	_, pending = m.SettleTriggerDelivery(ctx, leaseOne(), true)
	assert.False(t, pending)
	assert.Empty(t, pull(t, m, "events"))
}
