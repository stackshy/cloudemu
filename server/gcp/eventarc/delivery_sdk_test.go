package eventarc_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	eventarc "google.golang.org/api/eventarc/v1"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
	pubsub "google.golang.org/api/pubsub/v1"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	gcpprovider "github.com/stackshy/cloudemu/v2/providers/gcp"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	eventarcsrv "github.com/stackshy/cloudemu/v2/server/gcp/eventarc"
	crdriver "github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
)

const (
	pubsubPublished = "google.cloud.pubsub.topic.v1.messagePublished"
	waitTimeout     = 5 * time.Second
)

type deliveryEnv struct {
	ctx   context.Context
	cloud *gcpprovider.Provider
	url   string
	ea    *eventarc.Service
	ps    *pubsub.Service
}

func newDeliveryEnv(t *testing.T) *deliveryEnv {
	t.Helper()

	ctx := context.Background()
	cloud := cloudemu.NewGCP(config.WithGCPProjects(testProject))
	ts := httptest.NewServer(gcpserver.New(gcpserver.DriversFrom(cloud)))
	t.Cleanup(ts.Close)
	t.Cleanup(func() { _ = cloud.PubSub.Close() })

	opts := []option.ClientOption{option.WithEndpoint(ts.URL), option.WithoutAuthentication()}

	ea, err := eventarc.NewService(ctx, opts...)
	if err != nil {
		t.Fatal(err)
	}

	ps, err := pubsub.NewService(ctx, opts...)
	if err != nil {
		t.Fatal(err)
	}

	return &deliveryEnv{ctx: ctx, cloud: cloud, url: ts.URL, ea: ea, ps: ps}
}

// recorder is a Cloud Run handler that answers with the next status of a script
// (the last one repeats) and records what it received.
type recorder struct {
	mu       sync.Mutex
	statuses []int
	got      []crdriver.InvokeRequest
}

func (r *recorder) handle(_ context.Context, req crdriver.InvokeRequest) (crdriver.InvokeResponse, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	status := http.StatusOK
	if n := len(r.got); len(r.statuses) > 0 {
		status = r.statuses[min(n, len(r.statuses)-1)]
	}

	r.got = append(r.got, req)

	return crdriver.InvokeResponse{StatusCode: status}, nil
}

func (r *recorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()

	return len(r.got)
}

func (r *recorder) requests() []crdriver.InvokeRequest {
	r.mu.Lock()
	defer r.mu.Unlock()

	return append([]crdriver.InvokeRequest(nil), r.got...)
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()

	deadline := time.Now().Add(waitTimeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}

		time.Sleep(10 * time.Millisecond)
	}
}

// receiver creates a Cloud Run service backed by a recorder.
func (e *deliveryEnv) receiver(t *testing.T, name string, statuses ...int) *recorder {
	t.Helper()

	if _, err := e.cloud.CloudRun.CreateService(e.ctx, crdriver.ServiceConfig{
		Name: name, Project: testProject, Containers: []crdriver.Container{{Image: "gcr.io/demo/x"}},
	}); err != nil {
		t.Fatal(err)
	}

	rec := &recorder{statuses: statuses}
	e.cloud.CloudRun.RegisterHandler(name, rec.handle)

	return rec
}

func (e *deliveryEnv) createTrigger(t *testing.T, id string, filters []*eventarc.EventFilter, service string) *eventarc.Trigger {
	t.Helper()

	if _, err := e.ea.Projects.Locations.Triggers.Create(parent(), &eventarc.Trigger{
		EventFilters: filters,
		Destination:  &eventarc.Destination{CloudRun: &eventarc.CloudRun{Service: service, Region: testLocation}},
	}).TriggerId(id).Context(e.ctx).Do(); err != nil {
		t.Fatalf("Create %s: %v", id, err)
	}

	trig, err := e.ea.Projects.Locations.Triggers.Get(parent() + "/triggers/" + id).Context(e.ctx).Do()
	if err != nil {
		t.Fatalf("Get %s: %v", id, err)
	}

	return trig
}

func (e *deliveryEnv) publish(t *testing.T, topic, data string) {
	t.Helper()

	if _, err := e.ps.Projects.Topics.Publish(topic, &pubsub.PublishRequest{
		Messages: []*pubsub.PubsubMessage{{Data: data}},
	}).Context(e.ctx).Do(); err != nil {
		t.Fatalf("Publish: %v", err)
	}
}

func publishedFilter() []*eventarc.EventFilter {
	return []*eventarc.EventFilter{{Attribute: "type", Value: pubsubPublished}}
}

// TestPubSubTriggerDelivers drives the documented flow: create a Pub/Sub
// trigger, publish to the topic it reports, and receive the CloudEvent on the
// Cloud Run service. Deleting the trigger removes its transport.
func TestPubSubTriggerDelivers(t *testing.T) {
	e := newDeliveryEnv(t)
	rec := e.receiver(t, "receiver")
	trig := e.createTrigger(t, "ps", publishedFilter(), "receiver")

	topic, sub := trig.Transport.Pubsub.Topic, trig.Transport.Pubsub.Subscription
	if _, err := e.ps.Projects.Subscriptions.Get(sub).Context(e.ctx).Do(); err != nil {
		t.Fatalf("transport subscription: %v", err)
	}

	e.publish(t, topic, "aGk=")
	waitFor(t, "delivery", func() bool { return rec.count() == 1 })

	got := rec.requests()[0]
	if got.Headers["Ce-Type"][0] != pubsubPublished || !strings.Contains(string(got.Body), `"data":"aGk="`) {
		t.Fatalf("delivered = %+v", got)
	}

	if _, err := e.ea.Projects.Locations.Triggers.Delete(trig.Name).Context(e.ctx).Do(); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	_, err := e.ps.Projects.Topics.Get(topic).Context(e.ctx).Do()
	wantGoogleAPIError(t, err, 404, "")

	_, err = e.ps.Projects.Subscriptions.Get(sub).Context(e.ctx).Do()
	wantGoogleAPIError(t, err, 404, "")
}

// TestPublishedCloudEventAttributes: a message a publisher sends with ce-*
// attributes (a CloudEvent in binary content mode) is still a messagePublished
// event, and its attributes reach the destination inside the message.
func TestPublishedCloudEventAttributes(t *testing.T) {
	e := newDeliveryEnv(t)
	rec := e.receiver(t, "receiver")
	trig := e.createTrigger(t, "ce", publishedFilter(), "receiver")

	if _, err := e.ps.Projects.Topics.Publish(trig.Transport.Pubsub.Topic, &pubsub.PublishRequest{
		Messages: []*pubsub.PubsubMessage{{Data: "aGk=", Attributes: map[string]string{
			"ce-type": "com.example.order.created", "ce-source": "//example.com/orders", "ce-id": "order-1",
		}}},
	}).Context(e.ctx).Do(); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	waitFor(t, "delivery", func() bool { return rec.count() == 1 })

	got := rec.requests()[0]
	if got.Headers["Ce-Type"][0] != pubsubPublished || got.Headers["Ce-Id"][0] == "order-1" {
		t.Fatalf("headers = %v, want a messagePublished event", got.Headers)
	}

	for _, want := range []string{`"ce-type":"com.example.order.created"`, `"ce-source":"//example.com/orders"`, `"data":"aGk="`} {
		if !strings.Contains(string(got.Body), want) {
			t.Fatalf("body %s lacks %s", got.Body, want)
		}
	}
}

// TestTriggerRedeliversUntilAccepted: a destination that fails keeps the
// message, which is retried after the subscription's backoff until the
// destination accepts it, and is not delivered again after that.
func TestTriggerRedeliversUntilAccepted(t *testing.T) {
	e := newDeliveryEnv(t)
	rec := e.receiver(t, "flaky", http.StatusInternalServerError, http.StatusServiceUnavailable, http.StatusOK)
	trig := e.createTrigger(t, "retry", publishedFilter(), "flaky")

	e.publish(t, trig.Transport.Pubsub.Topic, "aGk=")
	waitFor(t, "first attempt", func() bool { return rec.count() == 1 })

	// Inside the backoff nothing is retried.
	e.cloud.PubSub.Tick(context.Background(), time.Now())
	time.Sleep(50 * time.Millisecond)

	if n := rec.count(); n != 1 {
		t.Fatalf("attempts inside the backoff = %d, want 1", n)
	}

	for want := 2; want <= 3; want++ {
		e.cloud.PubSub.Tick(context.Background(), time.Now().Add(time.Duration(want)*time.Minute))
		waitFor(t, "retry", func() bool { return rec.count() == want })
	}

	e.cloud.PubSub.Tick(context.Background(), time.Now().Add(time.Hour))
	time.Sleep(50 * time.Millisecond)

	if n := rec.count(); n != 3 {
		t.Fatalf("attempts after the destination accepted = %d, want 3", n)
	}

	ids := map[string]bool{}
	for _, r := range rec.requests() {
		ids[r.Headers["Ce-Id"][0]] = true
	}

	if len(ids) != 1 {
		t.Fatalf("redeliveries carry ce-ids %v, want the same id", ids)
	}
}

// TestPublishDoesNotWaitForDestination: publish returns before a slow
// destination answers.
func TestPublishDoesNotWaitForDestination(t *testing.T) {
	e := newDeliveryEnv(t)

	release := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		<-release
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(slow.Close)
	t.Cleanup(func() { close(release) })

	if _, err := e.ea.Projects.Locations.Triggers.Create(parent(), &eventarc.Trigger{
		EventFilters: publishedFilter(),
		Destination:  &eventarc.Destination{HttpEndpoint: &eventarc.HttpEndpoint{Uri: slow.URL}},
	}).TriggerId("slow").Context(e.ctx).Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	trig, err := e.ea.Projects.Locations.Triggers.Get(parent() + "/triggers/slow").Context(e.ctx).Do()
	if err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	for range 3 {
		e.publish(t, trig.Transport.Pubsub.Topic, "aGk=")
	}

	if d := time.Since(start); d > time.Second {
		t.Fatalf("publishing to a trigger with a blocked destination took %v", d)
	}
}

// TestTriggerDeliveryDuringPatch runs deliveries while the trigger is patched;
// run with -race.
func TestTriggerDeliveryDuringPatch(t *testing.T) {
	e := newDeliveryEnv(t)
	rec := e.receiver(t, "busy")
	trig := e.createTrigger(t, "busy", publishedFilter(), "busy")

	const (
		workers = 4
		rounds  = 25
	)

	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(2)

		go func() {
			defer wg.Done()

			for range rounds {
				e.publish(t, trig.Transport.Pubsub.Topic, "aGk=")
			}
		}()

		go func() {
			defer wg.Done()

			for i := range rounds {
				if _, err := e.ea.Projects.Locations.Triggers.Patch(trig.Name, &eventarc.Trigger{
					Labels: map[string]string{"round": strings.Repeat("x", w*rounds+i+1)},
				}).UpdateMask("labels").Context(e.ctx).Do(); err != nil {
					t.Errorf("Patch: %v", err)
				}
			}
		}()
	}

	wg.Wait()
	waitFor(t, "all deliveries", func() bool { return rec.count() == workers*rounds })
}

// TestConcurrentTriggerCreate: of concurrent creates of one trigger id exactly
// one succeeds, and it owns the only transport subscription.
func TestConcurrentTriggerCreate(t *testing.T) {
	e := newDeliveryEnv(t)
	e.receiver(t, "dst")

	const callers = 8

	var (
		wg sync.WaitGroup
		mu sync.Mutex
		ok int
	)

	for range callers {
		wg.Add(1)

		go func() {
			defer wg.Done()

			_, err := e.ea.Projects.Locations.Triggers.Create(parent(), &eventarc.Trigger{
				EventFilters: publishedFilter(),
				Destination:  &eventarc.Destination{CloudRun: &eventarc.CloudRun{Service: "dst", Region: testLocation}},
			}).TriggerId("dup").Context(e.ctx).Do()
			if err == nil {
				mu.Lock()
				ok++
				mu.Unlock()
			}
		}()
	}

	wg.Wait()

	if ok != 1 {
		t.Fatalf("successful creates = %d, want 1", ok)
	}

	subs, err := e.ps.Projects.Subscriptions.List("projects/" + testProject).Context(e.ctx).Do()
	if err != nil || len(subs.Subscriptions) != 1 {
		t.Fatalf("subscriptions = %+v, %v; want one", subs, err)
	}
}

// TestConcurrentTriggerCreateTwoServers: two servers on one provider take the
// name in the provider, so exactly one of their creates succeeds and the others
// get 409.
func TestConcurrentTriggerCreateTwoServers(t *testing.T) {
	const (
		rounds  = 20
		callers = 4 // per server
	)

	e := newDeliveryEnv(t)
	e.receiver(t, "dst")

	second := httptest.NewServer(gcpserver.New(gcpserver.DriversFrom(e.cloud)))
	t.Cleanup(second.Close)

	other, err := eventarc.NewService(e.ctx, option.WithEndpoint(second.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	for round := range rounds {
		id := fmt.Sprintf("dup-%d", round)
		errs := make(chan error, 2*callers)

		for _, svc := range []*eventarc.Service{e.ea, other} {
			for range callers {
				go func() {
					_, err := svc.Projects.Locations.Triggers.Create(parent(), &eventarc.Trigger{
						EventFilters: publishedFilter(),
						Destination:  &eventarc.Destination{CloudRun: &eventarc.CloudRun{Service: "dst", Region: testLocation}},
					}).TriggerId(id).Context(e.ctx).Do()
					errs <- err
				}()
			}
		}

		ok := 0

		for range 2 * callers {
			err := <-errs

			var apiErr *googleapi.Error

			switch {
			case err == nil:
				ok++
			case !errors.As(err, &apiErr) || apiErr.Code != http.StatusConflict:
				t.Errorf("Create: %v, want 409", err)
			}
		}

		if ok != 1 {
			t.Fatalf("round %d: successful creates = %d, want 1", round, ok)
		}
	}
}

// brokenTransport is a Pub/Sub whose topic goes away before the subscription
// of a new trigger is made.
type brokenTransport struct{ eventarcsrv.Transport }

func (brokenTransport) CreateManagedTopic(context.Context, string) error { return nil }
func (brokenTransport) DeleteManagedTopic(context.Context, string)       {}

func (brokenTransport) CreateManagedSubscription(_ context.Context, _, topic, _ string) error {
	return cerrors.Newf(cerrors.NotFound, "Resource '%s' was not found", topic)
}

// TestTriggerCreateTransportFailure: the client gets the transport's error and
// no trigger is left.
func TestTriggerCreateTransportFailure(t *testing.T) {
	h := eventarcsrv.New(cloudemu.NewGCP(config.WithGCPProjects(testProject)).Eventarc, config.RealClock{})
	h.SetTransport(brokenTransport{})

	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)

	svc, err := eventarc.NewService(t.Context(), option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	triggers := svc.Projects.Locations.Triggers

	var apiErr *googleapi.Error

	_, err = triggers.Create(parent(), &eventarc.Trigger{
		EventFilters: publishedFilter(),
		Destination:  &eventarc.Destination{CloudRun: &eventarc.CloudRun{Service: "dst", Region: testLocation}},
	}).TriggerId("t").Context(t.Context()).Do()
	if !errors.As(err, &apiErr) || apiErr.Code != http.StatusNotFound || !strings.Contains(apiErr.Message, "/topics/") {
		t.Fatalf("Create = %v, want 404 for the topic", err)
	}

	if list, err := triggers.List(parent()).Context(t.Context()).Do(); err != nil || len(list.Triggers) != 0 {
		t.Fatalf("triggers after the failed create = %+v, %v; want none", list, err)
	}
}

// TestStorageEventsHaveDistinctIDs: finalized, metadataUpdated and deleted of
// one object reach a trigger as events with different ce-ids.
func TestStorageEventsHaveDistinctIDs(t *testing.T) {
	e := newDeliveryEnv(t)
	rec := e.receiver(t, "gcs")

	for _, typ := range []string{"finalized", "metadataUpdated", "deleted"} {
		e.createTrigger(t, "gcs-"+strings.ToLower(typ), []*eventarc.EventFilter{
			{Attribute: "type", Value: "google.cloud.storage.object.v1." + typ},
			{Attribute: "bucket", Value: "evbkt"},
		}, "gcs")
	}

	storage := func(method, path, body string) {
		t.Helper()

		req, err := http.NewRequestWithContext(e.ctx, method, e.url+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}

		req.Header.Set("Content-Type", "application/json")

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()

		if resp.StatusCode >= http.StatusMultipleChoices {
			t.Fatalf("%s %s = %d", method, path, resp.StatusCode)
		}
	}

	storage(http.MethodPost, "/storage/v1/b?project="+testProject, `{"name":"evbkt"}`)
	storage(http.MethodPost, "/upload/storage/v1/b/evbkt/o?uploadType=media&name=a.txt", "hi")
	storage(http.MethodPatch, "/storage/v1/b/evbkt/o/a.txt", `{"metadata":{"k":"v"}}`)
	storage(http.MethodDelete, "/storage/v1/b/evbkt/o/a.txt", "")

	waitFor(t, "three storage events", func() bool { return rec.count() == 3 })

	ids := map[string]string{}
	for _, r := range rec.requests() {
		ids[r.Headers["Ce-Id"][0]] = r.Headers["Ce-Type"][0]
	}

	if len(ids) != 3 {
		t.Fatalf("events by ce-id = %v, want three distinct ids", ids)
	}
}

func TestSDKTriggerValidateOnlyAndNestedMask(t *testing.T) {
	svc, cloud := newFullEventarcService(t)
	ctx := context.Background()

	if _, err := cloud.CloudRun.CreateService(ctx, crdriver.ServiceConfig{
		Name: "s", Project: testProject, Containers: []crdriver.Container{{Image: "gcr.io/demo/x"}},
	}); err != nil {
		t.Fatal(err)
	}

	triggers := svc.Projects.Locations.Triggers
	tr := &eventarc.Trigger{
		EventFilters: []*eventarc.EventFilter{
			{Attribute: "type", Value: "google.cloud.storage.object.v1.finalized"}, {Attribute: "bucket", Value: "b"},
		},
		Destination: &eventarc.Destination{CloudRun: &eventarc.CloudRun{Service: "s", Region: testLocation}},
	}

	if _, err := triggers.Create(parent(), tr).TriggerId("t").ValidateOnly(true).Context(ctx).Do(); err != nil {
		t.Fatalf("validateOnly Create: %v", err)
	}

	name := parent() + "/triggers/t"
	_, err := triggers.Get(name).Context(ctx).Do()
	wantGoogleAPIError(t, err, 404, "Resource '"+name+"' was not found")

	if _, err := triggers.Create(parent(), tr).TriggerId("t").Context(ctx).Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	if _, err := triggers.Patch(name, &eventarc.Trigger{
		Destination: &eventarc.Destination{CloudRun: &eventarc.CloudRun{Path: "/p"}},
	}).UpdateMask("destination.cloudRun.path").Context(ctx).Do(); err != nil {
		t.Fatalf("Patch: %v", err)
	}

	got, err := triggers.Get(name).Context(ctx).Do()
	if err != nil || got.Destination.CloudRun.Path != "/p" || got.Destination.CloudRun.Service != "s" || len(got.Uid) != 36 {
		t.Fatalf("after patch = %+v, %v", got, err)
	}

	if _, err := triggers.GetIamPolicy(name).Context(ctx).Do(); err != nil {
		t.Fatalf("GetIamPolicy: %v", err)
	}
}

func TestSDKTriggerFieldRules(t *testing.T) {
	e := newDeliveryEnv(t)
	e.receiver(t, "s")
	triggers := e.ea.Projects.Locations.Triggers
	dest := &eventarc.Destination{CloudRun: &eventarc.CloudRun{Service: "s", Region: testLocation}}

	_, err := triggers.Create(parent(), &eventarc.Trigger{
		EventFilters: []*eventarc.EventFilter{{Attribute: "type", Value: "google.cloud.storage.object.v1.finalized"}},
		Destination:  dest,
	}).TriggerId("nobucket").Context(e.ctx).Do()
	wantGoogleAPIError(t, err, 400, "bucket")

	_, err = triggers.Create(parent(), &eventarc.Trigger{
		EventFilters: publishedFilter(), Destination: dest, RetryPolicy: &eventarc.RetryPolicy{MaxAttempts: 5},
	}).TriggerId("retries").Context(e.ctx).Do()
	wantGoogleAPIError(t, err, 400, "maxAttempts")

	trig := e.createTrigger(t, "etag", publishedFilter(), "s")

	_, err = triggers.Delete(trig.Name).Etag("stale").Context(e.ctx).Do()
	wantGoogleAPIError(t, err, 409, "etag")
}

// TestSDKTriggerReachesServiceOfItsRegion covers two services of one name: a
// trigger delivers to the one in its project and destination region.
func TestSDKTriggerReachesServiceOfItsRegion(t *testing.T) {
	e := newDeliveryEnv(t)
	topic := "projects/" + testProject + "/topics/orders"

	if _, err := e.ps.Projects.Topics.Create(topic, &pubsub.Topic{}).Context(e.ctx).Do(); err != nil {
		t.Fatal(err)
	}

	recs := map[string]*recorder{}

	for _, scope := range []string{
		testProject + "/europe-west1", testProject + "/" + testLocation, "other/" + testLocation,
	} {
		project, region, _ := strings.Cut(scope, "/")
		if _, err := e.cloud.CloudRun.CreateService(e.ctx, crdriver.ServiceConfig{
			Name: "dup", Project: project, Location: region, Containers: []crdriver.Container{{Image: "i"}},
		}); err != nil {
			t.Fatal(err)
		}

		recs[scope] = &recorder{}
		e.cloud.CloudRun.RegisterHandler("projects/"+project+"/locations/"+region+"/services/dup", recs[scope].handle)
	}

	trigger := &eventarc.Trigger{
		EventFilters: []*eventarc.EventFilter{{Attribute: "type", Value: "google.cloud.pubsub.topic.v1.messagePublished"}},
		Transport:    &eventarc.Transport{Pubsub: &eventarc.Pubsub{Topic: topic}},
		Destination:  &eventarc.Destination{CloudRun: &eventarc.CloudRun{Service: "dup", Region: "europe-west1"}},
	}
	if _, err := e.ea.Projects.Locations.Triggers.Create(parent(), trigger).TriggerId("t").Context(e.ctx).Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	e.publish(t, topic, "aGk=")
	waitFor(t, "the event in europe-west1", func() bool { return recs[testProject+"/europe-west1"].count() == 1 })

	for scope, rec := range recs {
		if scope != testProject+"/europe-west1" && rec.count() != 0 {
			t.Errorf("service in %s received the event", scope)
		}
	}

	trigger.Destination.CloudRun.Region = "asia-east1"
	_, err := e.ea.Projects.Locations.Triggers.Create(parent(), trigger).TriggerId("none").Context(e.ctx).Do()
	wantGoogleAPIError(t, err, 404, "dup")
}
