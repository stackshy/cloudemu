package pubsub_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
	pubsubv1 "google.golang.org/api/pubsub/v1"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	crmdriver "github.com/stackshy/cloudemu/v2/services/resourcemanager/driver"
)

// TestTopicGoneAfterProjectPurge: the topic and the subscription of a deleted
// project are gone after its retention, while a subscription another project has
// on the topic stays and reports the deleted topic.
func TestTopicGoneAfterProjectPurge(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	cloud := cloudemu.NewGCP(config.WithClock(clock), config.WithGCPProjects("other"))
	ctx := t.Context()

	if _, err := cloud.ResourceManager.CreateProject(ctx, &crmdriver.CreateProjectInput{ID: "purged"}); err != nil {
		t.Fatal(err)
	}

	// The Pub/Sub API alone, so the answers are those of the topics and not of
	// the project check.
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{PubSub: cloud.PubSub.Mock}))
	defer ts.Close()

	svc, err := pubsubv1.NewService(ctx, option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	const topic = "projects/purged/topics/purged-topic"

	if _, err := svc.Projects.Topics.Create(topic, &pubsubv1.Topic{}).Context(ctx).Do(); err != nil {
		t.Fatal(err)
	}

	for _, sub := range []string{"projects/purged/subscriptions/sub-1", "projects/other/subscriptions/sub-1"} {
		if _, err := svc.Projects.Subscriptions.Create(sub, &pubsubv1.Subscription{Topic: topic}).Context(ctx).Do(); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := cloud.ResourceManager.DeleteProject(ctx, "purged"); err != nil {
		t.Fatal(err)
	}

	tick := func() {
		for _, s := range cloud.Tickables() {
			s.Tick(ctx, clock.Now())
		}
	}

	tick()

	if _, err := svc.Projects.Topics.Get(topic).Context(ctx).Do(); err != nil {
		t.Fatalf("topic of a project pending deletion: %v", err)
	}

	clock.Advance(31 * 24 * time.Hour)
	tick()

	if _, err := svc.Projects.Topics.Get(topic).Context(ctx).Do(); httpCode(err) != http.StatusNotFound {
		t.Errorf("topic still exists after the purge: %v", err)
	}

	if _, err := svc.Projects.Subscriptions.Get("projects/purged/subscriptions/sub-1").Context(ctx).Do(); httpCode(err) != http.StatusNotFound {
		t.Errorf("subscription still exists after the purge: %v", err)
	}

	kept, err := svc.Projects.Subscriptions.Get("projects/other/subscriptions/sub-1").Context(ctx).Do()
	if err != nil || kept.Topic != "_deleted-topic_" {
		t.Errorf("subscription of the other project = %+v, %v", kept, err)
	}
}

func httpCode(err error) int {
	var ge *googleapi.Error
	if errors.As(err, &ge) {
		return ge.Code
	}

	return 0
}
