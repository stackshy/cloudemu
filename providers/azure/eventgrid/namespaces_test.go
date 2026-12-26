package eventgrid

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	nsSub = "sub1"
	nsRG  = "rg1"
)

func newNamespaceStack(t *testing.T, m *Mock, subProps string) {
	t.Helper()

	m.PutNamespace(&Namespace{Subscription: nsSub, ResourceGroup: nsRG, Name: "ns1", Location: "eastus"})

	_, _, err := m.PutNamespaceTopic(nsSub, nsRG, "ns1", "orders", nil)
	require.NoError(t, err)

	_, _, err = m.PutNamespaceSubscription(nsSub, nsRG, "ns1", "orders", "q1", json.RawMessage(subProps))
	require.NoError(t, err)
}

func publishTypes(t *testing.T, m *Mock, types ...string) {
	t.Helper()

	events := make([]PublishedCloudEvent, 0, len(types))
	for _, typ := range types {
		events = append(events, PublishedCloudEvent{Raw: json.RawMessage(`{"type":"` + typ + `"}`), Type: typ})
	}

	require.NoError(t, m.PublishToNamespaceTopic("ns1", "orders", events))
}

func TestNamespaceQueueLockExpiryAndMaxDelivery(t *testing.T) {
	m, fc := newTestMock()
	newNamespaceStack(t, m, `{"deliveryConfiguration":{"deliveryMode":"Queue","queue":{"receiveLockDurationInSeconds":30,"maxDeliveryCount":2}}}`)
	publishTypes(t, m, "a")

	got, err := m.ReceiveFromNamespaceSubscription("ns1", "orders", "q1", 10)
	require.NoError(t, err)
	require.Len(t, got, 1)

	fc.Advance(31 * time.Second)

	again, err := m.ReceiveFromNamespaceSubscription("ns1", "orders", "q1", 10)
	require.NoError(t, err)
	require.Len(t, again, 1, "an expired lock makes the event available again")
	assert.Equal(t, 2, again[0].DeliveryCount)

	ok, failed, err := m.SettleNamespaceEvents("ns1", "orders", "q1", SettleAcknowledge, []string{got[0].LockToken}, 0)
	require.NoError(t, err)
	assert.Empty(t, ok)
	assert.Equal(t, []string{got[0].LockToken}, failed, "the first lock token is stale")

	fc.Advance(31 * time.Second)

	last, err := m.ReceiveFromNamespaceSubscription("ns1", "orders", "q1", 10)
	require.NoError(t, err)
	assert.Empty(t, last, "the event is dropped after maxDeliveryCount deliveries")
}

func TestNamespaceQueueReleaseDelayRenewAndReject(t *testing.T) {
	m, fc := newTestMock()
	newNamespaceStack(t, m, `{"filtersConfiguration":{"includedEventTypes":["a","b"]}}`)
	publishTypes(t, m, "a", "b", "c")

	got, err := m.ReceiveFromNamespaceSubscription("ns1", "orders", "q1", 10)
	require.NoError(t, err)
	require.Len(t, got, 2, "type c is filtered out")

	_, _, err = m.SettleNamespaceEvents("ns1", "orders", "q1", SettleRelease, []string{got[0].LockToken}, 10*time.Second)
	require.NoError(t, err)

	_, _, err = m.SettleNamespaceEvents("ns1", "orders", "q1", SettleReject, []string{got[1].LockToken}, 0)
	require.NoError(t, err)

	none, err := m.ReceiveFromNamespaceSubscription("ns1", "orders", "q1", 10)
	require.NoError(t, err)
	assert.Empty(t, none, "a released event waits out its delay")

	fc.Advance(11 * time.Second)

	back, err := m.ReceiveFromNamespaceSubscription("ns1", "orders", "q1", 10)
	require.NoError(t, err)
	require.Len(t, back, 1)

	fc.Advance(50 * time.Second)

	ok, _, err := m.SettleNamespaceEvents("ns1", "orders", "q1", SettleRenewLock, []string{back[0].LockToken}, 0)
	require.NoError(t, err)
	assert.Len(t, ok, 1)

	fc.Advance(50 * time.Second)

	ok, _, err = m.SettleNamespaceEvents("ns1", "orders", "q1", SettleAcknowledge, []string{back[0].LockToken}, 0)
	require.NoError(t, err)
	assert.Len(t, ok, 1, "a renewed lock is still live past the original lock duration")
}

func TestNamespaceLifecycleAndKeys(t *testing.T) {
	m, _ := newTestMock()
	newNamespaceStack(t, m, `{}`)

	_, created := m.PutNamespace(&Namespace{Subscription: nsSub, ResourceGroup: nsRG, Name: "ns1", Location: "eastus"})
	assert.False(t, created)

	topics, err := m.ListNamespaceTopics(nsSub, nsRG, "ns1")
	require.NoError(t, err)
	assert.Len(t, topics, 1, "an update keeps the namespace's topics")

	k1, k2, err := m.NamespaceKeys(nsSub, nsRG, "ns1")
	require.NoError(t, err)

	n1, n2, err := m.RegenerateNamespaceKey(nsSub, nsRG, "ns1", "key2")
	require.NoError(t, err)
	assert.Equal(t, k1, n1)
	assert.NotEqual(t, k2, n2)

	_, _, err = m.PutNamespaceTopic(nsSub, nsRG, "missing", "orders", nil)
	require.Error(t, err)

	require.NoError(t, m.Purge(context.Background(), scope.Scope{Subscription: nsSub, ResourceGroup: nsRG}))
	assert.Empty(t, m.ListNamespaces(nsSub, ""))
}

func TestNamespaceSnapshotRoundTrip(t *testing.T) {
	ctx := context.Background()
	src, _ := newTestMock()
	newNamespaceStack(t, src, `{}`)
	publishTypes(t, src, "a")

	data, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	require.NoError(t, err)

	dst, _ := newTestMock()
	require.NoError(t, dst.Restore(ctx, data))

	got, err := dst.ReceiveFromNamespaceSubscription("ns1", "orders", "q1", 1)
	require.NoError(t, err)
	require.Len(t, got, 1, "queued events survive a snapshot round trip")
}

func TestRenderCloudEventBody(t *testing.T) {
	eg := &driver.Event{ID: "e1", DetailType: "Order.Created", Subject: "orders/1", Detail: `{"n":1}`, DataVersion: "2"}

	var ce map[string]any
	require.NoError(t, json.Unmarshal(renderCloudEventBody(eg, "/topics/t1"), &ce))
	assert.Equal(t, "1.0", ce["specversion"])
	assert.Equal(t, "/topics/t1", ce["source"], "an Event Grid event takes the topic as source")
	assert.Equal(t, "2", ce["dataschema"])

	native := &driver.Event{ID: "c1", DetailType: "T", Detail: `{"n":1}`, CloudEvent: &driver.CloudEventAttributes{
		Source: "/orders", DataContentType: "application/json", Extensions: map[string]any{"tenant": "acme"},
	}}

	require.NoError(t, json.Unmarshal(renderCloudEventBody(native, "/topics/t1"), &ce))
	assert.Equal(t, "/orders", ce["source"])
	assert.Equal(t, "acme", ce["tenant"])
	assert.Equal(t, map[string]any{"n": float64(1)}, ce["data"])
}
