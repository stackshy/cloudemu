package eventgrid

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/drivertest"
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

var testNamespace = driver.EventGridRef{Subscription: nsSub, ResourceGroup: nsRG, Name: "ns1"}

func newNamespaceStack(t *testing.T, m *Mock, subProps string) {
	t.Helper()

	_, _, err := m.PutNamespace(t.Context(), testNamespace, driver.EventGridNamespaceInput{Location: "eastus"})
	require.NoError(t, err)

	_, _, err = m.PutNamespaceTopic(t.Context(), testNamespace, "orders", nil)
	require.NoError(t, err)

	_, _, err = m.PutNamespaceSubscription(t.Context(), testNamespace, "orders", "q1", json.RawMessage(subProps))
	require.NoError(t, err)
}

func publishTypes(t *testing.T, m *Mock, types ...string) {
	t.Helper()

	events := make([]driver.EventGridPublishedEvent, 0, len(types))
	for _, typ := range types {
		events = append(events, driver.EventGridPublishedEvent{Raw: json.RawMessage(`{"type":"` + typ + `"}`), Type: typ})
	}

	require.NoError(t, m.PublishToNamespaceTopic(t.Context(), "ns1", "orders", events))
}

func TestNamespaceQueueLockExpiryAndMaxDelivery(t *testing.T) {
	m, fc := newTestMock()
	newNamespaceStack(t, m, `{"deliveryConfiguration":{"deliveryMode":"Queue","queue":{"receiveLockDurationInSeconds":30,"maxDeliveryCount":2}}}`)
	publishTypes(t, m, "a")

	got, err := m.ReceiveFromNamespaceSubscription(t.Context(), "ns1", "orders", "q1", 10)
	require.NoError(t, err)
	require.Len(t, got, 1)

	fc.Advance(31 * time.Second)

	again, err := m.ReceiveFromNamespaceSubscription(t.Context(), "ns1", "orders", "q1", 10)
	require.NoError(t, err)
	require.Len(t, again, 1, "an expired lock makes the event available again")
	assert.Equal(t, 2, again[0].DeliveryCount)

	ok, failed, err := m.SettleNamespaceEvents(t.Context(), "ns1", "orders", "q1", driver.EventGridSettleAcknowledge, []string{got[0].LockToken}, 0)
	require.NoError(t, err)
	assert.Empty(t, ok)
	assert.Equal(t, []string{got[0].LockToken}, failed, "the first lock token is stale")

	fc.Advance(31 * time.Second)

	last, err := m.ReceiveFromNamespaceSubscription(t.Context(), "ns1", "orders", "q1", 10)
	require.NoError(t, err)
	assert.Empty(t, last, "the event is dropped after maxDeliveryCount deliveries")
}

func TestNamespaceQueueReleaseDelayRenewAndReject(t *testing.T) {
	m, fc := newTestMock()
	newNamespaceStack(t, m, `{"filtersConfiguration":{"includedEventTypes":["a","b"]}}`)
	publishTypes(t, m, "a", "b", "c")

	got, err := m.ReceiveFromNamespaceSubscription(t.Context(), "ns1", "orders", "q1", 10)
	require.NoError(t, err)
	require.Len(t, got, 2, "type c is filtered out")

	_, _, err = m.SettleNamespaceEvents(t.Context(), "ns1", "orders", "q1", driver.EventGridSettleRelease, []string{got[0].LockToken}, 10*time.Second)
	require.NoError(t, err)

	_, _, err = m.SettleNamespaceEvents(t.Context(), "ns1", "orders", "q1", driver.EventGridSettleReject, []string{got[1].LockToken}, 0)
	require.NoError(t, err)

	none, err := m.ReceiveFromNamespaceSubscription(t.Context(), "ns1", "orders", "q1", 10)
	require.NoError(t, err)
	assert.Empty(t, none, "a released event waits out its delay")

	fc.Advance(11 * time.Second)

	back, err := m.ReceiveFromNamespaceSubscription(t.Context(), "ns1", "orders", "q1", 10)
	require.NoError(t, err)
	require.Len(t, back, 1)

	fc.Advance(50 * time.Second)

	ok, _, err := m.SettleNamespaceEvents(t.Context(), "ns1", "orders", "q1", driver.EventGridSettleRenewLock, []string{back[0].LockToken}, 0)
	require.NoError(t, err)
	assert.Len(t, ok, 1)

	fc.Advance(50 * time.Second)

	ok, _, err = m.SettleNamespaceEvents(t.Context(), "ns1", "orders", "q1", driver.EventGridSettleAcknowledge, []string{back[0].LockToken}, 0)
	require.NoError(t, err)
	assert.Len(t, ok, 1, "a renewed lock is still live past the original lock duration")
}

func TestNamespaceLifecycleAndKeys(t *testing.T) {
	m, _ := newTestMock()
	newNamespaceStack(t, m, `{}`)

	_, created, err := m.PutNamespace(t.Context(), testNamespace, driver.EventGridNamespaceInput{Location: "eastus"})
	require.NoError(t, err)
	assert.False(t, created)

	topics, err := m.ListNamespaceTopics(t.Context(), testNamespace)
	require.NoError(t, err)
	assert.Len(t, topics, 1, "an update keeps the namespace's topics")

	before, err := m.NamespaceKeys(t.Context(), testNamespace)
	require.NoError(t, err)

	after, err := m.RegenerateNamespaceKey(t.Context(), testNamespace, "key2")
	require.NoError(t, err)
	assert.Equal(t, before.Key1, after.Key1)
	assert.NotEqual(t, before.Key2, after.Key2)

	_, _, err = m.PutNamespaceTopic(t.Context(), driver.EventGridRef{Subscription: nsSub, ResourceGroup: nsRG, Name: "missing"}, "orders", nil)
	require.Error(t, err)

	require.NoError(t, m.Purge(context.Background(), scope.Scope{Subscription: nsSub, ResourceGroup: nsRG}))

	left, err := m.ListNamespaces(t.Context(), nsSub, "")
	require.NoError(t, err)
	assert.Empty(t, left)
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

	got, err := dst.ReceiveFromNamespaceSubscription(t.Context(), "ns1", "orders", "q1", 1)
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

func TestNamespaceReadsBackAzureDefaults(t *testing.T) {
	ctx := t.Context()
	m, _ := newTestMock()

	in := driver.EventGridNamespaceInput{Location: "eastus", Properties: json.RawMessage(`{"publicNetworkAccess":"Disabled"}`)}

	ns, _, err := m.PutNamespace(ctx, testNamespace, in)
	if err != nil {
		t.Fatal(err)
	}

	topic, _, err := m.PutNamespaceTopic(ctx, testNamespace, "t", nil)
	if err != nil {
		t.Fatal(err)
	}

	pull, _, err := m.PutNamespaceSubscription(ctx, testNamespace, "t", "pull", nil)
	if err != nil {
		t.Fatal(err)
	}

	push, _, err := m.PutNamespaceSubscription(ctx, testNamespace, "t", "push",
		json.RawMessage(`{"deliveryConfiguration":{"deliveryMode":"Push"}}`))
	if err != nil {
		t.Fatal(err)
	}

	for name, c := range map[string]struct {
		got  json.RawMessage
		want string
	}{
		"sku":       {ns.Sku, `{"name":"Standard","capacity":1}`},
		"namespace": {ns.Properties, `{"isZoneRedundant":false,"minimumTlsVersionAllowed":"1.2","publicNetworkAccess":"Disabled"}`},
		"topic":     {topic.Properties, `{"eventRetentionInDays":1,"inputSchema":"CloudEventSchemaV1_0","publisherType":"Custom"}`},
		"pull": {pull.Properties, `{"deliveryConfiguration":{"deliveryMode":"Queue","queue":{"eventTimeToLive":"P1D",` +
			`"maxDeliveryCount":10,"receiveLockDurationInSeconds":60}},"eventDeliverySchema":"CloudEventSchemaV1_0"}`},
		"push": {push.Properties, `{"deliveryConfiguration":{"deliveryMode":"Push"},"eventDeliverySchema":"CloudEventSchemaV1_0"}`},
	} {
		if string(c.got) != c.want {
			t.Errorf("%s = %s, want %s", name, c.got, c.want)
		}
	}
}

func TestNamespaceRefusals(t *testing.T) {
	ctx := t.Context()
	m, _ := newTestMock()

	receive := func(n int) func() error {
		return func() error {
			_, err := m.ReceiveFromNamespaceSubscription(ctx, "ns", "t", "s", n)
			return err
		}
	}

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{
			Name: "namespace without a location", Reason: "LocationRequired",
			Call: func() error {
				_, _, err := m.PutNamespace(ctx, testNamespace, driver.EventGridNamespaceInput{})
				return err
			},
			Message: "The location property is required for this definition.",
		},
		{Name: "receive 0", Call: receive(0), Reason: "BadRequest", Message: "maxEvents must be between 1 and 100."},
		{Name: "receive 101", Call: receive(101), Reason: "BadRequest", Message: "maxEvents must be between 1 and 100."},
		{
			Name: "settle nothing", Reason: "BadRequest",
			Call: func() error {
				_, _, err := m.SettleNamespaceEvents(ctx, "ns", "t", "s", driver.EventGridSettleRelease, nil, 0)
				return err
			},
			Message: "lockTokens must contain at least one token.",
		},
		{
			Name: "url of a queue subscription", Reason: "BadRequest",
			Call: func() error {
				_, err := m.SubscriptionURL(json.RawMessage(`{"destination":{"endpointType":"StorageQueue"}}`))
				return err
			},
			Message: "getFullUrl is only supported for WebHook destinations",
		},
	})

	url, err := m.SubscriptionURL(json.RawMessage(`{"destination":{"endpointType":"webhook","properties":{"endpointUrl":"http://x"}}}`))
	if err != nil || url != "http://x" {
		t.Errorf("url = %q, %v", url, err)
	}
}

func TestRestoreFillsTopicDefaults(t *testing.T) {
	ctx := t.Context()
	m, _ := newTestMock()

	seg := snapshot.Segment{State: []byte(`{"buses":{"old":{"info":{"Name":"old"}}}}`)}
	if err := m.Restore(ctx, seg); err != nil {
		t.Fatal(err)
	}

	got, err := m.GetEventBus(ctx, "old")
	if err != nil {
		t.Fatal(err)
	}

	if got.InputSchema != "EventGridSchema" || got.PublicNetworkAccess != "Enabled" {
		t.Errorf("restored topic = %q %q", got.InputSchema, got.PublicNetworkAccess)
	}
}
