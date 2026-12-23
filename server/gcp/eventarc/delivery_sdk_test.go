package eventarc_test

import (
	"context"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	eventarc "google.golang.org/api/eventarc/v1"
	"google.golang.org/api/option"
	pubsub "google.golang.org/api/pubsub/v1"

	"github.com/stackshy/cloudemu/v2"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	crdriver "github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
)

// TestPubSubTriggerDelivers drives the documented flow: create a Pub/Sub
// trigger, publish to the topic it reports, and receive the CloudEvent on the
// Cloud Run service.
func TestPubSubTriggerDelivers(t *testing.T) {
	ctx := context.Background()
	cloud := cloudemu.NewGCP()
	ts := httptest.NewServer(gcpserver.New(gcpserver.DriversFrom(cloud)))
	t.Cleanup(ts.Close)

	opts := []option.ClientOption{option.WithEndpoint(ts.URL), option.WithoutAuthentication()}

	svc, err := eventarc.NewService(ctx, opts...)
	if err != nil {
		t.Fatal(err)
	}

	ps, err := pubsub.NewService(ctx, opts...)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := cloud.CloudRun.CreateService(ctx, crdriver.ServiceConfig{Name: "receiver", Containers: []crdriver.Container{{Image: "gcr.io/demo/x"}}}); err != nil {
		t.Fatal(err)
	}

	var (
		mu   sync.Mutex
		got  []crdriver.InvokeRequest
		name = parent() + "/triggers/ps"
	)

	cloud.CloudRun.RegisterHandler("receiver", func(_ context.Context, r crdriver.InvokeRequest) (crdriver.InvokeResponse, error) {
		mu.Lock()
		defer mu.Unlock()

		got = append(got, r)

		return crdriver.InvokeResponse{StatusCode: 200}, nil
	})

	if _, err := svc.Projects.Locations.Triggers.Create(parent(), &eventarc.Trigger{
		EventFilters: []*eventarc.EventFilter{{Attribute: "type", Value: "google.cloud.pubsub.topic.v1.messagePublished"}},
		Destination:  &eventarc.Destination{CloudRun: &eventarc.CloudRun{Service: "receiver", Region: testLocation}},
	}).TriggerId("ps").Context(ctx).Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	trig, err := svc.Projects.Locations.Triggers.Get(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	topic, sub := trig.Transport.Pubsub.Topic, trig.Transport.Pubsub.Subscription
	if _, err := ps.Projects.Subscriptions.Get(sub).Context(ctx).Do(); err != nil {
		t.Fatalf("transport subscription: %v", err)
	}

	publish := func() {
		t.Helper()

		if _, err := ps.Projects.Topics.Publish(topic, &pubsub.PublishRequest{
			Messages: []*pubsub.PubsubMessage{{Data: "aGk="}},
		}).Context(ctx).Do(); err != nil {
			t.Fatalf("Publish: %v", err)
		}
	}

	publish()

	mu.Lock()
	defer mu.Unlock()

	if len(got) != 1 || got[0].Headers["Ce-Type"][0] != "google.cloud.pubsub.topic.v1.messagePublished" ||
		!strings.Contains(string(got[0].Body), `"data":"aGk="`) {
		t.Fatalf("delivered = %+v", got)
	}

	if _, err := svc.Projects.Locations.Triggers.Delete(name).Context(ctx).Do(); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	_, err = ps.Projects.Topics.Get(topic).Context(ctx).Do()
	wantGoogleAPIError(t, err, 404, "")

	_, err = ps.Projects.Subscriptions.Get(sub).Context(ctx).Do()
	wantGoogleAPIError(t, err, 404, "")
}

func TestSDKTriggerValidateOnlyAndNestedMask(t *testing.T) {
	svc, cloud := newFullEventarcService(t)
	ctx := context.Background()

	if _, err := cloud.CloudRun.CreateService(ctx, crdriver.ServiceConfig{Name: "s", Containers: []crdriver.Container{{Image: "gcr.io/demo/x"}}}); err != nil {
		t.Fatal(err)
	}

	triggers := svc.Projects.Locations.Triggers
	tr := &eventarc.Trigger{
		EventFilters: []*eventarc.EventFilter{{Attribute: "type", Value: "google.cloud.storage.object.v1.finalized"}},
		Destination:  &eventarc.Destination{CloudRun: &eventarc.CloudRun{Service: "s", Region: testLocation}},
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
