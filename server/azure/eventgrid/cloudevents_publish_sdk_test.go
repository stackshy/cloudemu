package eventgrid_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/messaging"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/messaging/eventgrid/azeventgrid"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/eventgrid/armeventgrid/v2"
)

// rawWebhook records the content type and body of each delivery.
type rawWebhook struct {
	*httptest.Server

	mu     sync.Mutex
	bodies []string
	types  []string
}

func newRawWebhook(t *testing.T) *rawWebhook {
	t.Helper()

	rw := &rawWebhook{}
	rw.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isValidation(r) {
			return
		}

		b, _ := io.ReadAll(r.Body)

		rw.mu.Lock()
		rw.bodies = append(rw.bodies, string(b))
		rw.types = append(rw.types, r.Header.Get("Content-Type"))
		rw.mu.Unlock()

		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(rw.Close)

	return rw
}

func (rw *rawWebhook) waitFor(n int) (bodies, types []string) {
	deadline := time.Now().Add(3 * time.Second)

	for {
		rw.mu.Lock()
		b, ct := append([]string(nil), rw.bodies...), append([]string(nil), rw.types...)
		rw.mu.Unlock()

		if len(b) >= n || time.Now().After(deadline) {
			return b, ct
		}

		time.Sleep(20 * time.Millisecond)
	}
}

func publisherFor(t *testing.T, ts *httptest.Server, topic, key string) *azeventgrid.Client {
	t.Helper()

	c, err := azeventgrid.NewClientWithSharedKeyCredential("https://"+topic+".eastus-1.eventgrid.azure.net/api/events",
		azcore.NewKeyCredential(key), &azeventgrid.ClientOptions{ClientOptions: azcore.ClientOptions{
			Transport: hostRewriter{ts: ts}, Retry: policy.RetryOptions{MaxRetries: -1},
		}})
	if err != nil {
		t.Fatalf("azeventgrid client: %v", err)
	}

	return c
}

func createSchemaTopic(ctx context.Context, t *testing.T, cf *armeventgrid.ClientFactory, name string, schema armeventgrid.InputSchema) {
	t.Helper()

	poller, err := cf.NewTopicsClient().BeginCreateOrUpdate(ctx, testRG, name, armeventgrid.Topic{
		Location:   to.Ptr("eastus"),
		Properties: &armeventgrid.TopicProperties{InputSchema: to.Ptr(schema)},
	}, nil)
	if err != nil {
		t.Fatalf("create topic: %v", err)
	}

	if _, err := poller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("create topic poll: %v", err)
	}
}

func topicKey1(ctx context.Context, t *testing.T, cf *armeventgrid.ClientFactory, name string) string {
	t.Helper()

	keys, err := cf.NewTopicsClient().ListSharedAccessKeys(ctx, testRG, name, nil)
	if err != nil {
		t.Fatalf("list keys: %v", err)
	}

	return *keys.Key1
}

func TestSDKCloudEventsTopicDeliversCloudEvents(t *testing.T) {
	ctx := context.Background()
	cf, ts := newEGFactory(t)
	hook := newRawWebhook(t)

	createSchemaTopic(ctx, t, cf, "ce-orders", armeventgrid.InputSchemaCloudEventSchemaV10)

	subPoller, err := cf.NewTopicEventSubscriptionsClient().BeginCreateOrUpdate(ctx, testRG, "ce-orders", "hook",
		armeventgrid.EventSubscription{Properties: &armeventgrid.EventSubscriptionProperties{
			EventDeliverySchema: to.Ptr(armeventgrid.EventDeliverySchemaCloudEventSchemaV10),
			Destination: &armeventgrid.WebHookEventSubscriptionDestination{
				EndpointType: to.Ptr(armeventgrid.EndpointTypeWebHook),
				Properties:   &armeventgrid.WebHookEventSubscriptionDestinationProperties{EndpointURL: to.Ptr(hook.URL)},
			},
		}}, nil)
	if err != nil {
		t.Fatalf("create subscription: %v", err)
	}

	if _, err := subPoller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("subscription poll: %v", err)
	}

	pub := publisherFor(t, ts, "ce-orders", topicKey1(ctx, t, cf, "ce-orders"))

	ev, err := messaging.NewCloudEvent("/orders", "Order.Created", map[string]int{"total": 3}, &messaging.CloudEventOptions{
		Subject:    to.Ptr("orders/1"),
		Extensions: map[string]any{"tenant": "acme"},
	})
	if err != nil {
		t.Fatalf("NewCloudEvent: %v", err)
	}

	if _, err := pub.PublishCloudEvents(ctx, []messaging.CloudEvent{ev}, nil); err != nil {
		t.Fatalf("PublishCloudEvents: %v", err)
	}

	bodies, types := hook.waitFor(1)
	if len(bodies) != 1 {
		t.Fatalf("deliveries = %d, want 1", len(bodies))
	}

	var got map[string]any
	if err := json.Unmarshal([]byte(bodies[0]), &got); err != nil {
		t.Fatalf("delivery is not one CloudEvent: %v (%s)", err, bodies[0])
	}

	for k, want := range map[string]any{
		"specversion": "1.0", "id": ev.ID, "source": "/orders", "type": "Order.Created", "subject": "orders/1", "tenant": "acme",
	} {
		if got[k] != want {
			t.Errorf("%s = %v, want %v", k, got[k], want)
		}
	}

	if !strings.HasPrefix(types[0], "application/cloudevents+json") {
		t.Errorf("content type = %q, want application/cloudevents+json", types[0])
	}
}

func TestSDKPublishRejectsWrongSchemaKeyAndSize(t *testing.T) {
	ctx := context.Background()
	cf, ts := newEGFactory(t)

	createSchemaTopic(ctx, t, cf, "eg-orders", armeventgrid.InputSchemaEventGridSchema)
	createSchemaTopic(ctx, t, cf, "ce-only", armeventgrid.InputSchemaCloudEventSchemaV10)

	egEvent := azeventgrid.Event{
		ID: to.Ptr("e1"), Subject: to.Ptr("orders/1"), EventType: to.Ptr("Order.Created"),
		EventTime: to.Ptr(time.Now()), Data: map[string]int{"n": 1}, DataVersion: to.Ptr("1.0"),
	}

	_, err := publisherFor(t, ts, "eg-orders", topicKey1(ctx, t, cf, "eg-orders")).
		PublishEvents(ctx, []azeventgrid.Event{egEvent}, nil)
	if err != nil {
		t.Fatalf("PublishEvents with key1: %v", err)
	}

	_, err = publisherFor(t, ts, "eg-orders", "bm90LWEta2V5").
		PublishEvents(ctx, []azeventgrid.Event{egEvent}, nil)
	wantStatus(t, err, http.StatusUnauthorized)

	_, err = publisherFor(t, ts, "ce-only", topicKey1(ctx, t, cf, "ce-only")).
		PublishEvents(ctx, []azeventgrid.Event{egEvent}, nil)
	wantStatus(t, err, http.StatusBadRequest)

	_, err = publisherFor(t, ts, "eg-orders", topicKey1(ctx, t, cf, "eg-orders")).
		PublishEvents(ctx, []azeventgrid.Event{{ID: to.Ptr("e2"), Data: map[string]int{}}}, nil)
	wantStatus(t, err, http.StatusBadRequest)

	big := egEvent
	big.Data = strings.Repeat("a", 1<<20)

	_, err = publisherFor(t, ts, "eg-orders", topicKey1(ctx, t, cf, "eg-orders")).
		PublishEvents(ctx, []azeventgrid.Event{big}, nil)
	wantStatus(t, err, http.StatusRequestEntityTooLarge)
}

func wantStatus(t *testing.T, err error, want int) {
	t.Helper()

	var re *azcore.ResponseError
	if !errors.As(err, &re) || re.StatusCode != want {
		t.Fatalf("publish error = %v, want HTTP %d", err, want)
	}
}
