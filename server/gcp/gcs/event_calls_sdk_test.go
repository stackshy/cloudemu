package gcs_test

import (
	"net/http/httptest"
	"testing"

	"cloud.google.com/go/storage"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/recorder"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// TestSDKUploadRecordsOnlyStorageCalls: an upload publishes its event, and the
// recorder holds only the storage calls of the client.
func TestSDKUploadRecordsOnlyStorageCalls(t *testing.T) {
	rec := recorder.New(config.RealClock{})
	cloud := cloudemu.NewGCP(config.WithGCPProjects(notifProject), config.WithProjectID(notifProject), config.WithInterceptors(rec))

	ts := httptest.NewServer(gcpserver.NewFromProvider(cloud))
	t.Cleanup(ts.Close)

	client, err := storage.NewClient(t.Context(), sdkconfig.GCP(ts.URL+"/storage/v1/", ts.Client(), "")...)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = client.Close() })

	if _, err := cloud.PubSub.CreateTopic(t.Context(), "changes", &mqdriver.PubSubTopicSettings{}); err != nil {
		t.Fatal(err)
	}

	// The topic keeps a message only while a subscription waits for it.
	if _, err := cloud.PubSub.CreateSubscription(t.Context(), "reader",
		&mqdriver.PubSubSubscriptionSettings{Topic: "projects/" + notifProject + "/topics/changes"}); err != nil {
		t.Fatal(err)
	}

	bucket := client.Bucket("recorded")
	if err := bucket.Create(t.Context(), notifProject, nil); err != nil {
		t.Fatal(err)
	}

	if _, err := bucket.AddNotification(t.Context(), &storage.Notification{
		TopicProjectID: notifProject, TopicID: "changes", PayloadFormat: storage.JSONPayload,
	}); err != nil {
		t.Fatal(err)
	}

	rec.Reset()
	uploadObject(t, bucket, "k", "v")

	for _, c := range rec.Calls() {
		if c.Service != "storage" || c.Operation == "ListNotificationConfigs" {
			t.Errorf("the upload recorded %s.%s, which the client did not call", c.Service, c.Operation)
		}
	}

	if log := cloud.PubSub.TopicLog(notifProject, "changes"); len(log.Messages) != 1 {
		t.Errorf("the topic holds %d messages, want the event of the upload", len(log.Messages))
	}
}
