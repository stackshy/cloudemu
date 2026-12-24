package gcs_test

import (
	"context"
	"testing"

	"cloud.google.com/go/storage"
)

// Overwrites, metadata updates, versioned deletes and copies emit the event
// types real GCS emits.
func TestNotificationEventTypes(t *testing.T) {
	ctx := context.Background()
	e := newNotifEnv(t)
	b := e.createBucket(t, "b-events")
	topic := e.createTopic(t, "t-events")
	sub := e.createSubscription(t, "s-events", topic)

	if _, err := b.AddNotification(ctx, &storage.Notification{
		TopicProjectID: notifProject, TopicID: "t-events", PayloadFormat: storage.JSONPayload,
	}); err != nil {
		t.Fatalf("AddNotification: %v", err)
	}

	uploadObject(t, b, "k", "one")
	uploadObject(t, b, "k", "two")

	if _, err := b.Object("k").Update(ctx, storage.ObjectAttrsToUpdate{ContentType: "text/csv"}); err != nil {
		t.Fatal(err)
	}

	if _, err := b.Object("copy").CopierFrom(b.Object("k")).Run(ctx); err != nil {
		t.Fatal(err)
	}

	if _, err := b.Update(ctx, storage.BucketAttrsToUpdate{VersioningEnabled: true}); err != nil {
		t.Fatal(err)
	}

	if err := b.Object("k").Delete(ctx); err != nil {
		t.Fatal(err)
	}

	got := map[string]int{}
	overwrote := false

	for _, m := range e.pullMessages(t, sub, 6) {
		got[m.Message.Attributes["eventType"]]++
		overwrote = overwrote || m.Message.Attributes["overwroteGeneration"] != ""
	}

	want := map[string]int{
		storage.ObjectFinalizeEvent: 3, storage.ObjectDeleteEvent: 1,
		storage.ObjectMetadataUpdateEvent: 1, storage.ObjectArchiveEvent: 1,
	}

	for event, n := range want {
		if got[event] != n {
			t.Errorf("%s = %d, want %d (all: %v)", event, got[event], n, got)
		}
	}

	if !overwrote {
		t.Error("overwrite finalize must carry overwroteGeneration")
	}
}
