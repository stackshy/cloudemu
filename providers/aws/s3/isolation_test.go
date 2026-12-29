package s3

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// TestMetadataIsolation locks the boundary-copy behavior: mutating the
// metadata map a caller passed to PutObject, or the map returned from
// HeadObject, must not change what the store holds.
func TestMetadataIsolation(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	if err := m.CreateBucket(ctx, "iso"); err != nil {
		t.Fatal(err)
	}

	meta := map[string]string{"owner": "team-a"}
	if err := m.PutObject(ctx, "iso", "k", []byte("v"), "text/plain", meta); err != nil {
		t.Fatal(err)
	}

	// Caller mutates their map after the put.
	meta["owner"] = "attacker"
	meta["extra"] = "leaked"

	info, err := m.HeadObject(ctx, "iso", "k")
	if err != nil {
		t.Fatal(err)
	}
	if info.Metadata["owner"] != "team-a" || len(info.Metadata) != 1 {
		t.Fatalf("stored metadata corrupted by caller mutation: %v", info.Metadata)
	}

	// Caller mutates the returned map; the store must be unaffected.
	info.Metadata["owner"] = "mutated"
	again, err := m.HeadObject(ctx, "iso", "k")
	if err != nil {
		t.Fatal(err)
	}
	if again.Metadata["owner"] != "team-a" {
		t.Fatalf("stored metadata corrupted via returned map: %v", again.Metadata)
	}
}

// TestLifecycleConfigIsolation edits the returned rules and reads them again.
func TestLifecycleConfigIsolation(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	requireNoError(t, m.CreateBucket(ctx, "iso"))
	requireNoError(t, m.PutLifecycleConfig(ctx, "iso", driver.LifecycleConfig{
		Rules: []driver.LifecycleRule{{ID: "r1", Enabled: true, ExpirationDays: 1}},
	}))

	got, err := m.GetLifecycleConfig(ctx, "iso")
	requireNoError(t, err)

	got.Rules[0].ID = "changed"
	got.Rules = nil

	again, err := m.GetLifecycleConfig(ctx, "iso")
	requireNoError(t, err)
	assertEqual(t, 1, len(again.Rules))
	assertEqual(t, "r1", again.Rules[0].ID)
}

// TestBucketNotificationIsolation edits the slice passed in and the one
// returned; neither may reach the stored configuration.
func TestBucketNotificationIsolation(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	requireNoError(t, m.CreateBucket(ctx, "iso"))

	edit := func(n *driver.BucketNotification) {
		n.ID = "changed"
		n.Events[0] = "changed"
		n.Filters[0].Value = "changed"
	}

	in := []driver.BucketNotification{{
		ID: "n1", Target: driver.NotifyQueue, ARN: "arn:aws:sqs:us-east-1:000000000000:q",
		Events:  []string{"s3:ObjectCreated:*"},
		Filters: []driver.NotificationFilterRule{{Name: "prefix", Value: "in/"}},
	}}
	requireNoError(t, m.PutBucketNotification(ctx, "iso", in))
	edit(&in[0])

	for _, after := range []string{"the put", "the get"} {
		got, err := m.GetBucketNotification(ctx, "iso")
		requireNoError(t, err)

		if got[0].ID != "n1" || got[0].Events[0] != "s3:ObjectCreated:*" || got[0].Filters[0].Value != "in/" {
			t.Errorf("an edit after %s changed the stored configuration: %+v", after, got[0])
		}

		edit(&got[0])
	}
}
