package eventarc

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/outbound/outboundtest"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	crdriver "github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	sdrv "github.com/stackshy/cloudemu/v2/services/serverless/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeFunctionInvoker records the invocations a dispatch drove.
type fakeFunctionInvoker struct {
	mu    sync.Mutex
	calls []sdrv.InvokeInput
}

func (f *fakeFunctionInvoker) Invoke(_ context.Context, input sdrv.InvokeInput) (*sdrv.InvokeOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.calls = append(f.calls, input)

	return &sdrv.InvokeOutput{StatusCode: 200}, nil
}

func (f *fakeFunctionInvoker) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return len(f.calls)
}

func (*fakeCloudRun) GetTriggerService(context.Context, string, string, string) (*crdriver.Service, error) {
	return &crdriver.Service{}, nil
}

// fakeCloudRun records the requests delivered to a service.
type fakeCloudRun struct {
	name string
	reqs []crdriver.InvokeRequest
}

func (f *fakeCloudRun) Invoke(_ context.Context, name string, req crdriver.InvokeRequest) (*crdriver.InvokeResponse, error) {
	f.name = name
	f.reqs = append(f.reqs, req)

	return &crdriver.InvokeResponse{StatusCode: 200}, nil
}

const pubsubEventType = "google.cloud.pubsub.topic.v1.messagePublished"

func typeFilterPattern(t *testing.T, eventType string) string {
	t.Helper()

	b, err := json.Marshal([]eventFilter{{Attribute: "type", Value: eventType}})
	require.NoError(t, err)

	return string(b)
}

func setTrigger(t *testing.T, m *Mock, channel, name, pattern string, dest *triggerDestination) {
	t.Helper()

	_, err := m.PutRule(context.Background(), &driver.RuleConfig{
		Name:         name,
		EventBus:     channel,
		EventPattern: pattern,
	})
	require.NoError(t, err)

	if dest != nil {
		input, err := json.Marshal(dest)
		require.NoError(t, err)

		err = m.PutTargets(context.Background(), channel, name, []driver.Target{
			{ID: destinationTargetID, Input: string(input)},
		})
		require.NoError(t, err)
	}
}

func TestDispatchToCloudFunctionDestination(t *testing.T) {
	m, _ := newTestMock()
	fn := &fakeFunctionInvoker{}
	m.SetFunctionInvoker(fn)

	createTestChannel(t, m, "eventarc-us-central1")
	setTrigger(t, m, "eventarc-us-central1", "trg", typeFilterPattern(t, pubsubEventType),
		&triggerDestination{CloudFunction: "projects/p/locations/l/functions/my-fn"})

	_, err := m.PutEvents(context.Background(), []driver.Event{{
		EventBus:   "eventarc-us-central1",
		Source:     "//pubsub.googleapis.com/projects/p/topics/t",
		DetailType: pubsubEventType,
		Detail:     `{"message":{"data":"aGVsbG8="}}`,
	}})
	require.NoError(t, err)

	require.Equal(t, 1, fn.count())
	call := fn.calls[0]
	assert.Equal(t, "my-fn", call.FunctionName)
	assert.Equal(t, "Event", call.InvokeType)

	var env cloudEventEnvelope
	require.NoError(t, json.Unmarshal(call.Payload, &env))
	assert.Equal(t, cloudEventSpecVersion, env.SpecVersion)
	assert.Equal(t, pubsubEventType, env.Type)
	assert.NotEmpty(t, env.ID)
	assert.JSONEq(t, `{"message":{"data":"aGVsbG8="}}`, string(env.Data))
}

func TestDispatchSkipsNonMatchingEvent(t *testing.T) {
	m, _ := newTestMock()
	fn := &fakeFunctionInvoker{}
	m.SetFunctionInvoker(fn)

	createTestChannel(t, m, "eventarc-us-central1")
	setTrigger(t, m, "eventarc-us-central1", "trg", typeFilterPattern(t, pubsubEventType),
		&triggerDestination{CloudFunction: "projects/p/locations/l/functions/my-fn"})

	_, err := m.PutEvents(context.Background(), []driver.Event{{
		EventBus:   "eventarc-us-central1",
		DetailType: "google.cloud.storage.object.v1.finalized",
	}})
	require.NoError(t, err)

	assert.Equal(t, 0, fn.count())
}

func TestDispatchDisabledTriggerNotInvoked(t *testing.T) {
	m, _ := newTestMock()
	fn := &fakeFunctionInvoker{}
	m.SetFunctionInvoker(fn)

	createTestChannel(t, m, "eventarc-us-central1")
	setTrigger(t, m, "eventarc-us-central1", "trg", typeFilterPattern(t, pubsubEventType),
		&triggerDestination{CloudFunction: "projects/p/locations/l/functions/my-fn"})
	require.NoError(t, m.DisableRule(context.Background(), "eventarc-us-central1", "trg"))

	_, err := m.PutEvents(context.Background(), []driver.Event{{
		EventBus:   "eventarc-us-central1",
		DetailType: pubsubEventType,
	}})
	require.NoError(t, err)

	assert.Equal(t, 0, fn.count())
}

func TestDispatchToCloudRunDestination(t *testing.T) {
	m, _ := newTestMock()
	cr := &fakeCloudRun{}
	m.SetCloudRunInvoker(cr)

	createTestChannel(t, m, "eventarc-us-central1")
	setTrigger(t, m, "eventarc-us-central1", "trg", typeFilterPattern(t, pubsubEventType),
		&triggerDestination{CloudRun: &cloudRunDestination{Service: "my-svc", Path: "events"}})

	_, err := m.PutEvents(context.Background(), []driver.Event{{
		EventBus:   "eventarc-us-central1",
		DetailType: pubsubEventType,
		Detail:     `{"k":"v"}`,
	}})
	require.NoError(t, err)

	require.Len(t, cr.reqs, 1, "cloud run service should have received the event")
	assert.Equal(t, "my-svc", cr.name)
	assert.Equal(t, "/events", cr.reqs[0].Path)
	assert.Equal(t, []string{pubsubEventType}, cr.reqs[0].Headers["Ce-Type"])
	assert.JSONEq(t, `{"k":"v"}`, string(cr.reqs[0].Body))
}

func TestDispatchNilPeersNoPanicStillStores(t *testing.T) {
	m, _ := newTestMock() // no SetFunctionInvoker / SetCloudRunInvoker

	createTestChannel(t, m, "eventarc-us-central1")
	setTrigger(t, m, "eventarc-us-central1", "trg", typeFilterPattern(t, pubsubEventType),
		&triggerDestination{CloudFunction: "projects/p/locations/l/functions/my-fn"})

	res, err := m.PutEvents(context.Background(), []driver.Event{{
		EventBus:   "eventarc-us-central1",
		DetailType: pubsubEventType,
	}})
	require.NoError(t, err)
	assert.Equal(t, 1, res.SuccessCount)

	history, err := m.GetEventHistory(context.Background(), "eventarc-us-central1", 0)
	require.NoError(t, err)
	assert.Len(t, history, 1)
}

func TestDispatchTriggerWithoutDestinationStores(t *testing.T) {
	m, _ := newTestMock()
	fn := &fakeFunctionInvoker{}
	m.SetFunctionInvoker(fn)

	createTestChannel(t, m, "eventarc-us-central1")
	// Trigger with a matching filter but no destination target.
	setTrigger(t, m, "eventarc-us-central1", "trg", typeFilterPattern(t, pubsubEventType), nil)

	res, err := m.PutEvents(context.Background(), []driver.Event{{
		EventBus:   "eventarc-us-central1",
		DetailType: pubsubEventType,
	}})
	require.NoError(t, err)

	assert.Equal(t, 1, res.SuccessCount)
	assert.Equal(t, 0, fn.count())
}

func TestMatchPathPattern(t *testing.T) {
	cases := []struct {
		pattern, value string
		want           bool
	}{
		{"users/*", "users/alice", true},
		{"users/*", "users/alice/posts", false},
		{"users/{id}/posts/*", "users/alice/posts/p1", true},
		{"users/**", "users", true},
		{"users/**", "users/a/b/c", true},
		{"objects/images/*.png", "objects/images/cat.png", true},
		{"objects/images/*.png", "objects/images/cat.jpg", false},
		{"**", "anything/at/all", true},
	}

	for _, c := range cases {
		assert.Equal(t, c.want, MatchPathPattern(c.pattern, c.value), "%s vs %s", c.pattern, c.value)
	}
}

func TestDispatchPathPatternFilter(t *testing.T) {
	m, _ := newTestMock()
	fn := &fakeFunctionInvoker{}
	m.SetFunctionInvoker(fn)

	createTestChannel(t, m, "eventarc-us-central1")

	pattern, err := json.Marshal([]eventFilter{
		{Attribute: "type", Value: "google.cloud.firestore.document.v1.written"},
		{Attribute: "document", Operator: driver.EventarcMatchPathPattern, Value: "users/{id}"},
	})
	require.NoError(t, err)

	setTrigger(t, m, "eventarc-us-central1", "trg", string(pattern),
		&triggerDestination{CloudFunction: "projects/p/locations/l/functions/my-fn"})

	for _, doc := range []string{"users/alice", "users/alice/posts/p1", "orders/o1"} {
		_, err := m.PutEvents(context.Background(), []driver.Event{{
			EventBus:   "eventarc-us-central1",
			DetailType: "google.cloud.firestore.document.v1.written",
			Detail:     `{"document":"` + doc + `"}`,
		}})
		require.NoError(t, err)
	}

	assert.Equal(t, 1, fn.count())
}

// TestDispatchDoesNotBlockPublish: PutEvents returns while a trigger's HTTP
// endpoint hangs, and a restore and a close both end the deliveries of the
// state they replace.
func TestDispatchDoesNotBlockPublish(t *testing.T) {
	const channel = "eventarc-us-central1"

	ctx := context.Background()
	m, _ := newTestMock()
	hook := outboundtest.Hang(t)

	createTestChannel(t, m, channel)
	setTrigger(t, m, channel, "trg", typeFilterPattern(t, pubsubEventType), &triggerDestination{HTTPEndpoint: &httpDestination{URI: hook.URL}})

	seg, err := snapshottest.Take(ctx, m, snapshot.Options{})
	require.NoError(t, err)

	publish := func() {
		events := make([]driver.Event, maxDeliveries+20)
		for i := range events {
			events[i] = driver.Event{EventBus: channel, DetailType: pubsubEventType}
		}

		res, err := m.PutEvents(ctx, events)
		require.NoError(t, err)
		assert.Equal(t, len(events), res.SuccessCount)
	}

	outboundtest.CheckQueued(t, hook, maxDeliveries, publish, func() error { return m.Restore(ctx, seg) })
	outboundtest.CheckQueued(t, hook, maxDeliveries, publish, m.Close)
}
