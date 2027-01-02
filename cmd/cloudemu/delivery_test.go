//go:build unix

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/messaging/eventgrid/azeventgrid"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/eventgrid/armeventgrid/v2"
	eventarc "google.golang.org/api/eventarc/v1"
	monitoring "google.golang.org/api/monitoring/v3"
	pubsub "google.golang.org/api/pubsub/v1"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// Delivery row limits.
const (
	// publishLimit is how long a publish may take while a subscriber hangs.
	publishLimit = time.Second
	// deliveryWait is how long a delivery to a healthy endpoint may take.
	deliveryWait = 10 * time.Second
	// hookHold is how long the webhook of the reset phase takes to answer.
	hookHold = 2 * time.Second
	// hookCancelWait is how soon after a reset the open deliveries end. It is
	// shorter than hookHold, so an answer does not pass for a cancel.
	hookCancelWait  = time.Second
	hookQuietWait   = 3 * time.Second
	resetPhaseCount = 20
	// hookBacklog is how many answered POSTs a hook keeps for the test to read.
	hookBacklog = 16
)

// TestServeDelivery holds the rows of deliveries to a user's HTTP endpoint. An
// Azure Monitor action-group webhook is TestServeMetrics/serve/azure-metric-alert-fires.
func TestServeDelivery(t *testing.T) {
	runServeRows(t, []serveRow{
		{Name: "serve/eventgrid-publish-not-blocked", Leg: servetest.LegAzure, Run: eventGridPublishNotBlocked},
		{Name: "serve/eventgrid-webhook-delivers", Leg: servetest.LegAzure, Run: eventGridWebhookDelivers},
		{Name: "serve/eventarc-http-delivers", Leg: servetest.LegGCP, Run: eventarcHTTPDelivers},
		{Name: "serve/gcp-alert-webhook-delivers", Leg: servetest.LegGCP, Run: gcpAlertWebhookDelivers},
	})
}

// eventGridPublishNotBlocked is W10. A publish returns while the webhook of a
// subscription hangs, and the event is delivered. A reset ends the deliveries
// in flight, and nothing reaches the webhook after it.
func eventGridPublishNotBlocked(t *testing.T, inst *servetest.Instance) error {
	inst.SkipInDocker(t, "the webhook listens on the test's 127.0.0.1")

	ctx := t.Context()
	hook := newHook(t)

	pub, err := eventGridTopic(ctx, inst, "w10-hang", hook.srv.URL)
	if err != nil {
		return err
	}

	start := time.Now()
	if _, err := pub.PublishEvents(ctx, gridEvents(1), nil); err != nil {
		return fmt.Errorf("PublishEvents: %w", err)
	}

	if took := time.Since(start); took > publishLimit {
		return fmt.Errorf("%w: PublishEvents took %v while the webhook hangs, want at most %v", errUnexpected, took, publishLimit)
	}

	hook.release()

	if err := hook.waitHeader(deliveryWait, "Aeg-Event-Type", "Notification"); err != nil {
		return err
	}

	return eventGridStopsOnReset(t, inst)
}

func eventGridStopsOnReset(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	sink := newSlowSink(t, hookHold)

	pub, err := eventGridTopic(ctx, inst, "w10-reset", sink.url())
	if err != nil {
		return err
	}

	if _, err := pub.PublishEvents(ctx, gridEvents(resetPhaseCount), nil); err != nil {
		return fmt.Errorf("PublishEvents: %w", err)
	}

	if err := sink.waitArrival(firstArrivalWait); err != nil {
		return err
	}

	if err := inst.Admin().Reset(ctx); err != nil {
		return fmt.Errorf("reset: %w", err)
	}

	resetAt := time.Now()

	if open := sink.waitIdle(hookCancelWait); open > 0 {
		return fmt.Errorf("%w: %d webhook deliveries still open %v after the reset", errUnexpected, open, hookCancelWait)
	}

	time.Sleep(time.Until(resetAt.Add(hookQuietWait)))

	if n := sink.arrivedAfter(resetAt.Add(resetGrace)); n > 0 {
		return fmt.Errorf("%w: %d webhook deliveries arrived after the reset", errUnexpected, n)
	}

	return nil
}

// eventGridWebhookDelivers publishes to a topic with a healthy webhook
// subscriber, which gets the event as an Event Grid notification.
func eventGridWebhookDelivers(t *testing.T, inst *servetest.Instance) error {
	inst.SkipInDocker(t, "the webhook listens on the test's 127.0.0.1")

	ctx := t.Context()
	hook := newHook(t)
	hook.release()

	pub, err := eventGridTopic(ctx, inst, "w10-ok", hook.srv.URL)
	if err != nil {
		return err
	}

	if _, err := pub.PublishEvents(ctx, gridEvents(1), nil); err != nil {
		return fmt.Errorf("PublishEvents: %w", err)
	}

	return hook.waitHeader(deliveryWait, "Aeg-Event-Type", "Notification")
}

// eventGridTopic creates a topic with a webhook subscription and returns a
// publisher for it.
func eventGridTopic(ctx context.Context, inst *servetest.Instance, name, hook string) (*azeventgrid.Client, error) {
	const group = "w10-rg"

	c, err := newAzureClients(ctx, inst)
	if err != nil {
		return nil, err
	}

	if err := c.group(ctx, group); err != nil {
		return nil, err
	}

	f, err := armeventgrid.NewClientFactory(azureSub, sdkconfig.AzureCredential(), azureOpts(inst))
	if err != nil {
		return nil, err
	}

	topic, err := f.NewTopicsClient().BeginCreateOrUpdate(ctx, group, name, armeventgrid.Topic{Location: to.Ptr("eastus")}, nil)
	if err != nil {
		return nil, fmt.Errorf("topic: %w", err)
	}

	if _, err := topic.PollUntilDone(ctx, nil); err != nil {
		return nil, fmt.Errorf("topic: %w", err)
	}

	sub, err := f.NewTopicEventSubscriptionsClient().BeginCreateOrUpdate(ctx, group, name, "hook", armeventgrid.EventSubscription{
		Properties: &armeventgrid.EventSubscriptionProperties{
			Destination: &armeventgrid.WebHookEventSubscriptionDestination{
				EndpointType: to.Ptr(armeventgrid.EndpointTypeWebHook),
				Properties:   &armeventgrid.WebHookEventSubscriptionDestinationProperties{EndpointURL: to.Ptr(hook)},
			},
		},
	}, nil)
	if err != nil {
		return nil, fmt.Errorf("event subscription: %w", err)
	}

	if _, err := sub.PollUntilDone(ctx, nil); err != nil {
		return nil, fmt.Errorf("event subscription: %w", err)
	}

	keys, err := f.NewTopicsClient().ListSharedAccessKeys(ctx, group, name, nil)
	if err != nil {
		return nil, fmt.Errorf("topic keys: %w", err)
	}

	return azeventgrid.NewClientWithSharedKeyCredential("https://"+name+".eastus-1.eventgrid.azure.net/api/events",
		azcore.NewKeyCredential(*keys.Key1), &azeventgrid.ClientOptions{ClientOptions: azcore.ClientOptions{
			Transport: azureHostTransport{inst: inst}, Retry: policy.RetryOptions{MaxRetries: -1},
		}})
}

// azureHostTransport sends a data plane request to the Azure listener with the
// host the client chose.
type azureHostTransport struct{ inst *servetest.Instance }

func (a azureHostTransport) Do(req *http.Request) (*http.Response, error) {
	out := req.Clone(req.Context())
	out.Host = req.URL.Host

	target, err := http.NewRequestWithContext(req.Context(), http.MethodGet, a.inst.URL[servetest.Azure], http.NoBody)
	if err != nil {
		return nil, err
	}

	out.URL.Scheme, out.URL.Host = target.URL.Scheme, target.URL.Host

	return a.inst.HTTPClient().Do(out)
}

func gridEvents(n int) []azeventgrid.Event {
	events := make([]azeventgrid.Event, n)
	for i := range events {
		events[i] = azeventgrid.Event{
			ID: to.Ptr(fmt.Sprintf("e%d", i)), Subject: to.Ptr("orders/1"), EventType: to.Ptr("Order.Created"),
			EventTime: to.Ptr(time.Now()), Data: map[string]int{"total": i}, DataVersion: to.Ptr("1.0"),
		}
	}

	return events
}

// eventarcHTTPDelivers publishes a message to the transport topic of an
// Eventarc trigger, whose HTTP endpoint gets it as a CloudEvent.
func eventarcHTTPDelivers(t *testing.T, inst *servetest.Instance) error {
	inst.SkipInDocker(t, "the trigger's endpoint listens on the test's 127.0.0.1")

	const (
		project   = "projects/" + defaultProject
		topic     = project + "/topics/w10"
		eventType = "google.cloud.pubsub.topic.v1.messagePublished"
	)

	ctx := t.Context()
	hook := newHook(t)
	hook.release()

	ps, err := gcpClient(ctx, inst, "/", pubsub.NewService)
	if err != nil {
		return err
	}

	ea, err := gcpClient(ctx, inst, "/", eventarc.NewService)
	if err != nil {
		return err
	}

	if err := errors.Join(
		gcpDo(ps.Projects.Topics.Create(topic, &pubsub.Topic{}).Context(ctx).Do),
		gcpDo(ea.Projects.Locations.Triggers.Create(project+"/locations/us-central1", &eventarc.Trigger{
			EventFilters: []*eventarc.EventFilter{{Attribute: "type", Value: eventType}},
			Transport:    &eventarc.Transport{Pubsub: &eventarc.Pubsub{Topic: topic}},
			Destination:  &eventarc.Destination{HttpEndpoint: &eventarc.HttpEndpoint{Uri: hook.srv.URL}},
		}).TriggerId("w10").Context(ctx).Do),
		gcpDo(ps.Projects.Topics.Publish(topic, &pubsub.PublishRequest{
			Messages: []*pubsub.PubsubMessage{{Data: "aGk="}},
		}).Context(ctx).Do),
	); err != nil {
		return err
	}

	return hook.waitHeader(deliveryWait, "Ce-Type", eventType)
}

// gcpAlertWebhookDelivers writes a custom metric over an alert policy's
// threshold: the incident reaches the policy's webhook channel.
func gcpAlertWebhookDelivers(t *testing.T, inst *servetest.Instance) error {
	inst.SkipInDocker(t, "the webhook listens on the test's 127.0.0.1")

	const (
		project    = "projects/" + defaultProject
		metricType = "custom.googleapis.com/app/failures"
	)

	ctx := t.Context()
	hook := newHook(t)
	hook.release()

	mon, err := gcpClient(ctx, inst, "/", monitoring.NewService)
	if err != nil {
		return err
	}

	channel, err := mon.Projects.NotificationChannels.Create(project, &monitoring.NotificationChannel{
		Type: "webhook_tokenauth", Labels: map[string]string{"url": hook.srv.URL},
	}).Context(ctx).Do()
	if err != nil {
		return fmt.Errorf("notification channel: %w", err)
	}

	value := 99.0
	if err := errors.Join(
		gcpDo(mon.Projects.AlertPolicies.Create(project, &monitoring.AlertPolicy{
			DisplayName: "failures", Combiner: "OR", NotificationChannels: []string{channel.Name},
			Conditions: []*monitoring.Condition{{DisplayName: "failures > 10", ConditionThreshold: &monitoring.MetricThreshold{
				Filter:     `metric.type="` + metricType + `" AND resource.type="global"`,
				Comparison: "COMPARISON_GT", ThresholdValue: 10, Duration: "0s",
			}}},
		}).Context(ctx).Do),
		gcpDo(mon.Projects.TimeSeries.Create(project, &monitoring.CreateTimeSeriesRequest{TimeSeries: []*monitoring.TimeSeries{{
			Metric: &monitoring.Metric{Type: metricType}, Resource: &monitoring.MonitoredResource{Type: "global"},
			Points: []*monitoring.Point{{
				Interval: &monitoring.TimeInterval{EndTime: time.Now().UTC().Format(time.RFC3339)},
				Value:    &monitoring.TypedValue{DoubleValue: &value},
			}},
		}}}).Context(ctx).Do),
	); err != nil {
		return err
	}

	return hook.wait(deliveryWait)
}

// hook is a webhook that answers no POST before release.
type hook struct {
	srv      *httptest.Server
	open     chan struct{}
	answered chan http.Header
}

func newHook(t *testing.T) *hook {
	t.Helper()

	h := &hook{open: make(chan struct{}), answered: make(chan http.Header, hookBacklog)}
	h.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)

		select {
		case <-h.open:
		case <-r.Context().Done():
			return
		}

		w.WriteHeader(http.StatusOK)

		select {
		case h.answered <- r.Header:
		default:
		}
	}))
	t.Cleanup(h.srv.Close)

	return h
}

func (h *hook) release() { close(h.open) }

func (h *hook) wait(limit time.Duration) error {
	return h.waitHeader(limit, "", "")
}

// waitHeader waits for an answered POST whose header has the wanted value. It
// passes over others, such as the validation event of a new Event Grid webhook.
func (h *hook) waitHeader(limit time.Duration, name, want string) error {
	timeout := time.After(limit)
	seen := "no POST"

	for {
		select {
		case got := <-h.answered:
			if name == "" || got.Get(name) == want {
				return nil
			}

			seen = fmt.Sprintf("only a POST with %s %q, want %q,", name, got.Get(name), want)
		case <-timeout:
			return fmt.Errorf("%w: the endpoint got %s within %v", errUnexpected, seen, limit)
		}
	}
}
