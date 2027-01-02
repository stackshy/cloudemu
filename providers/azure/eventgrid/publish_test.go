package eventgrid

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

func accountOperation(verb string) *driver.ResourceOperation {
	return &driver.ResourceOperation{
		Subscription: "s1", ResourceGroup: "rg1", ResourceURI: accountID,
		Provider: "Microsoft.Storage", Name: "Microsoft.Storage/storageAccounts/" + verb, CorrelationID: "c1",
		HTTP: driver.ResourceOperationRequest{Method: "PUT", URL: accountID},
	}
}

// blockingFunction is a Functions backend whose invocations last until their
// context ends.
type blockingFunction struct{ calls atomic.Int32 }

func (f *blockingFunction) InvokeExternal(ctx context.Context, _ string, _ []byte) error {
	f.calls.Add(1)
	<-ctx.Done()

	return ctx.Err()
}

func subscribeFunction(t *testing.T, m *Mock, scopeID string) *blockingFunction {
	t.Helper()

	fn := &blockingFunction{}
	m.SetFunctionInvoker(fn)

	_, err := m.PutScopedSubscription(context.Background(), scopeID, driver.EventGridSubscription{
		Name:       "fn",
		Properties: json.RawMessage(destinationResourceJSON("AzureFunction", groupID+"/providers/Microsoft.Web/sites/app/functions/f", "")),
	})
	require.NoError(t, err)

	return fn
}

// TestPublishResourceEvents: an operation raises its event at each scope that
// has a listener, with the type of its verb.
func TestPublishResourceEvents(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	receiver := newWebhookReceiver(t)

	t.Cleanup(func() { _ = m.Close() })

	require.NoError(t, m.PublishResourceEvents(ctx, accountOperation("write")), "no listener")

	sub := driver.EventGridSubscription{Name: "hook", Properties: json.RawMessage(destinationJSON(receiver.URL))}

	_, err := m.PutScopedSubscription(ctx, subID, sub)
	require.NoError(t, err)

	_, err = m.CreateOrUpdateSystemTopic(ctx, ref("rm"), driver.EventGridSystemTopicInput{Source: groupID})
	require.NoError(t, err)
	require.NoError(t, m.PutSystemTopicSubscription(ctx, ref("rm"), sub))

	want := 0

	for verb, eventType := range map[string]string{
		"write":           "Microsoft.Resources.ResourceWriteSuccess",
		"delete":          "Microsoft.Resources.ResourceDeleteSuccess",
		"listKeys/action": "Microsoft.Resources.ResourceActionSuccess",
	} {
		require.NoError(t, m.PublishResourceEvents(ctx, accountOperation(verb)))

		want += 2
		got := receiver.wait(t, want)[want-2:]

		for _, e := range got {
			assert.Equal(t, eventType, e.EventType)
			assert.Equal(t, accountID, e.Subject)
			assert.Contains(t, string(e.Data), `"correlationId":"c1"`)
			assert.Contains(t, string(e.Data), `"operationName":"Microsoft.Storage/storageAccounts/`+verb+`"`)
		}

		assert.ElementsMatch(t, []string{subID, groupID}, []string{got[0].Topic, got[1].Topic})
	}
}

// TestResourceEventsStopWithTheState: a restore and a close cancel the publish
// in flight and drop the queued ones, and a close takes no new ones.
func TestResourceEventsStopWithTheState(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	fn := subscribeFunction(t, m, groupID)

	seg, err := snapshottest.Take(ctx, m, snapshot.Options{})
	require.NoError(t, err)

	for range 2 {
		stopResourceEvents(t, m, fn, "restore", func() error { return m.Restore(ctx, seg) })
	}

	stopResourceEvents(t, m, fn, "close", m.Close)

	require.NoError(t, m.PublishResourceEvents(ctx, accountOperation("write")))
	time.Sleep(50 * time.Millisecond)
	assert.Zero(t, fn.calls.Load(), "an event was published after Close")
}

func stopResourceEvents(t *testing.T, m *Mock, fn *blockingFunction, name string, stop func() error) {
	t.Helper()

	for range resourceEventWorkers + 20 {
		require.NoError(t, m.PublishResourceEvents(context.Background(), accountOperation("write")))
	}

	require.Eventually(t, func() bool { return fn.calls.Load() == resourceEventWorkers }, 5*time.Second, time.Millisecond, name)

	done := make(chan error, 1)
	go func() { done <- stop() }()

	select {
	case err := <-done:
		require.NoError(t, err, name)
	case <-time.After(5 * time.Second):
		t.Fatalf("%s waits for a publish in flight", name)
	}

	time.Sleep(50 * time.Millisecond)
	assert.EqualValues(t, resourceEventWorkers, fn.calls.Swap(0), "%s: a queued event was published", name)
}

// TestResourceEventsFullQueueCountsDrops: the events the full queue does not
// take count as DroppedEventCount.
func TestResourceEventsFullQueueCountsDrops(t *testing.T) {
	m, _ := newTestMock()
	m.resourceEvents = lifecycle.NewPool(m.opts, "test", 1, 1)
	fn := subscribeFunction(t, m, groupID)

	mon := &fakeMonitoring{}
	m.SetMonitoring(mon)

	publish := func() { require.NoError(t, m.PublishResourceEvents(context.Background(), accountOperation("write"))) }

	publish()
	require.Eventually(t, func() bool { return fn.calls.Load() == 1 }, 5*time.Second, time.Millisecond)

	for range 4 {
		publish()
	}

	dropped := 0

	for _, d := range mon.data {
		if d.MetricName == "DroppedEventCount" {
			assert.Equal(t, "/subscriptions/s1/resourcegroups/rg1", d.Dimensions["topicName"])

			dropped++
		}
	}

	assert.Equal(t, 3, dropped, "one publish runs and one waits; the other three are dropped")

	m.SetMonitoring(nil)
	require.NoError(t, m.Close())
}

// TestPublishInBackgroundStopsOnClose: a publish returns at once and is
// delivered on the provider's pool; closing the provider, as a shutdown does,
// cancels a delivery in flight, and nothing is delivered or queued afterwards.
func TestPublishInBackgroundStopsOnClose(t *testing.T) {
	var calls atomic.Int32

	done := make(chan struct{})
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isValidation(r) {
			return
		}

		calls.Add(1)

		select {
		case <-r.Context().Done():
		case <-done:
			w.WriteHeader(http.StatusOK)
		}
	}))

	t.Cleanup(func() {
		close(done)
		hook.Close()
	})

	ctx := context.Background()
	m, _ := newTestMock()

	_, err := m.PutScopedSubscription(ctx, groupID, driver.EventGridSubscription{
		Name: "hook", Properties: json.RawMessage(destinationJSON(hook.URL)),
	})
	require.NoError(t, err)

	for range maxDeliveries + 20 {
		require.NoError(t, m.PublishResourceEvents(ctx, accountOperation("write")))
	}

	require.Eventually(t, func() bool { return calls.Load() == maxDeliveries }, 5*time.Second, 5*time.Millisecond)

	closed := make(chan struct{})

	go func() {
		_ = m.Close()

		close(closed)
	}()

	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return: a delivery outlived it")
	}

	got := calls.Load()
	require.NoError(t, m.PublishResourceEvents(ctx, accountOperation("write")))
	time.Sleep(100 * time.Millisecond)

	assert.Equal(t, got, calls.Load(), "no delivery after Close")
}
