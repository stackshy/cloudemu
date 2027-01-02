package eventarc_test

import (
	"testing"

	eventarc "google.golang.org/api/eventarc/v1"
	pubsub "google.golang.org/api/pubsub/v1"

	crdriver "github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
)

// TestSDKTriggerReachesServiceMadeWithoutRegion delivers to a service that was
// created without a region, whatever region the destination names.
func TestSDKTriggerReachesServiceMadeWithoutRegion(t *testing.T) {
	e := newDeliveryEnv(t)
	topic := "projects/" + testProject + "/topics/orders"

	if _, err := e.ps.Projects.Topics.Create(topic, &pubsub.Topic{}).Context(e.ctx).Do(); err != nil {
		t.Fatal(err)
	}

	if _, err := e.cloud.CloudRun.CreateService(e.ctx, crdriver.ServiceConfig{
		Name: "tf", Project: testProject, Containers: []crdriver.Container{{Image: "i"}},
	}); err != nil {
		t.Fatal(err)
	}

	rec := &recorder{}
	e.cloud.CloudRun.RegisterHandler("tf", rec.handle)

	trigger := &eventarc.Trigger{
		EventFilters: []*eventarc.EventFilter{{Attribute: "type", Value: "google.cloud.pubsub.topic.v1.messagePublished"}},
		Transport:    &eventarc.Transport{Pubsub: &eventarc.Pubsub{Topic: topic}},
		Destination:  &eventarc.Destination{CloudRun: &eventarc.CloudRun{Service: "tf", Region: "europe-west1"}},
	}
	if _, err := e.ea.Projects.Locations.Triggers.Create(parent(), trigger).TriggerId("t").Context(e.ctx).Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	e.publish(t, topic, "aGk=")
	waitFor(t, "the event", func() bool { return rec.count() == 1 })
}
