package pubsub_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"google.golang.org/api/option"
	"google.golang.org/api/pubsub/v1"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestSDKProjectNumberInNames names a project by its number in the paths and
// in the names inside the bodies.
func TestSDKProjectNumberInNames(t *testing.T) {
	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	ts := httptest.NewServer(gcpserver.New(gcpserver.DriversFrom(cloud)))
	t.Cleanup(ts.Close)

	svc, err := pubsub.NewService(context.Background(), option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	p := "projects/" + cloud.ResourceManager.NumberForID("demo")

	schema, err := svc.Projects.Schemas.Create(p, &pubsub.Schema{
		Type: "AVRO", Definition: `{"type":"record","name":"r","fields":[{"name":"a","type":"string"}]}`,
	}).SchemaId("rows").Do()
	if err != nil {
		t.Fatal(err)
	}

	for _, topic := range []string{"main", "dead"} {
		if _, err := svc.Projects.Topics.Create(p+"/topics/"+topic, &pubsub.Topic{}).Do(); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := svc.Projects.Topics.Create(p+"/topics/typed", &pubsub.Topic{
		SchemaSettings: &pubsub.SchemaSettings{Schema: p + "/schemas/rows", Encoding: "JSON"},
	}).Do(); err != nil {
		t.Errorf("topic with schema %s by number: %v", schema.Name, err)
	}

	sub, err := svc.Projects.Subscriptions.Create(p+"/subscriptions/work", &pubsub.Subscription{
		Topic:            p + "/topics/main",
		DeadLetterPolicy: &pubsub.DeadLetterPolicy{DeadLetterTopic: p + "/topics/dead", MaxDeliveryAttempts: 5},
	}).Do()
	if err != nil || sub.Topic != "projects/demo/topics/main" {
		t.Fatalf("subscription = %+v, %v", sub, err)
	}

	if _, err := svc.Projects.Snapshots.Create(p+"/snapshots/snap",
		&pubsub.CreateSnapshotRequest{Subscription: p + "/subscriptions/work"}).Do(); err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	if _, err := svc.Projects.Subscriptions.Seek(p+"/subscriptions/work",
		&pubsub.SeekRequest{Snapshot: p + "/snapshots/snap"}).Do(); err != nil {
		t.Errorf("seek: %v", err)
	}
}
