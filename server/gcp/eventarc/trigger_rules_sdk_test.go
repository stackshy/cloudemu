package eventarc_test

import (
	"testing"

	eventarc "google.golang.org/api/eventarc/v1"
)

func TestSDKTriggerDestinationShape(t *testing.T) {
	e := newDeliveryEnv(t)
	e.receiver(t, "s")
	triggers := e.ea.Projects.Locations.Triggers

	for name, dest := range map[string]*eventarc.Destination{
		"two kinds":      {CloudRun: &eventarc.CloudRun{Service: "s"}, HttpEndpoint: &eventarc.HttpEndpoint{Uri: "http://x"}},
		"partial gke":    {Gke: &eventarc.GKE{Cluster: "c"}},
		"non-http uri":   {HttpEndpoint: &eventarc.HttpEndpoint{Uri: "ftp://x"}},
		"short workflow": {Workflow: "wf"},
	} {
		_, err := triggers.Create(parent(), &eventarc.Trigger{EventFilters: publishedFilter(), Destination: dest}).
			TriggerId("shape").Context(e.ctx).Do()
		if err == nil {
			t.Fatalf("%s: Create succeeded, want 400", name)
		}

		wantGoogleAPIError(t, err, 400, "")
	}

	if _, err := triggers.Create(parent(), &eventarc.Trigger{
		EventFilters: publishedFilter(),
		Destination: &eventarc.Destination{Gke: &eventarc.GKE{
			Cluster: "c", Location: testLocation, Namespace: "default", Service: "svc",
		}},
	}).TriggerId("gke").Context(e.ctx).Do(); err != nil {
		t.Fatalf("Create with a gke destination: %v", err)
	}
}

func TestSDKTriggerChannelAndMasks(t *testing.T) {
	e := newDeliveryEnv(t)
	e.receiver(t, "s")
	triggers := e.ea.Projects.Locations.Triggers
	dest := &eventarc.Destination{CloudRun: &eventarc.CloudRun{Service: "s", Region: testLocation}}
	channel := parent() + "/channels/ch"

	_, err := triggers.Create(parent(), &eventarc.Trigger{
		EventFilters: publishedFilter(), Destination: dest, Channel: channel,
	}).TriggerId("on-channel").Context(e.ctx).Do()
	wantGoogleAPIError(t, err, 404, channel)

	_, err = triggers.Create(parent(), &eventarc.Trigger{
		EventFilters: publishedFilter(), Destination: dest, Channel: "channels/ch",
	}).TriggerId("on-channel").Context(e.ctx).Do()
	wantGoogleAPIError(t, err, 400, "channel")

	if _, err := e.ea.Projects.Locations.Channels.Create(parent(), &eventarc.Channel{}).
		ChannelId("ch").Context(e.ctx).Do(); err != nil {
		t.Fatalf("Channels.Create: %v", err)
	}

	if _, err := triggers.Create(parent(), &eventarc.Trigger{
		EventFilters: publishedFilter(), Destination: dest, Channel: channel,
	}).TriggerId("on-channel").Context(e.ctx).Do(); err != nil {
		t.Fatalf("Create on a channel: %v", err)
	}

	name := parent() + "/triggers/on-channel"

	if _, err := triggers.Patch(name, &eventarc.Trigger{ServiceAccount: "sa@demo.iam.gserviceaccount.com"}).
		UpdateMask("service_account").Context(e.ctx).Do(); err != nil {
		t.Fatalf("Patch with a snake_case mask: %v", err)
	}

	_, err = triggers.Patch(name, &eventarc.Trigger{Channel: "other"}).UpdateMask("channel").Context(e.ctx).Do()
	wantGoogleAPIError(t, err, 400, "update_mask")

	got, err := triggers.Get(name).Context(e.ctx).Do()
	if err != nil || got.ServiceAccount != "sa@demo.iam.gserviceaccount.com" || got.Channel != channel {
		t.Fatalf("trigger = %+v, %v", got, err)
	}

	if _, err := triggers.Delete(name).ValidateOnly(true).Context(e.ctx).Do(); err != nil {
		t.Fatalf("validateOnly Delete: %v", err)
	}

	if _, err := triggers.Get(name).Context(e.ctx).Do(); err != nil {
		t.Fatalf("Get after validateOnly delete: %v", err)
	}

	if _, err := triggers.Delete(parent() + "/triggers/ghost").AllowMissing(true).Context(e.ctx).Do(); err != nil {
		t.Fatalf("Delete allowMissing: %v", err)
	}

	if _, err := triggers.Patch(parent()+"/triggers/upserted", &eventarc.Trigger{
		EventFilters: publishedFilter(), Destination: dest,
	}).AllowMissing(true).Context(e.ctx).Do(); err != nil {
		t.Fatalf("Patch allowMissing: %v", err)
	}

	_, err = triggers.GetIamPolicy(parent() + "/triggers/ghost").Context(e.ctx).Do()
	wantGoogleAPIError(t, err, 404, "")

	list, err := e.ea.Projects.Locations.Channels.List(parent()).PageSize(1).Context(e.ctx).Do()
	if err != nil || len(list.Channels) != 1 {
		t.Fatalf("Channels.List = %+v, %v", list, err)
	}
}
