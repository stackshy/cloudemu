package pubsub_test

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"google.golang.org/api/option"
	pubsubv1 "google.golang.org/api/pubsub/v1"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

const (
	retTopic = "projects/demo/topics/ret-topic"
	retSub   = "projects/demo/subscriptions/ret-sub"
)

func newClockedService(t *testing.T) (*pubsubv1.Service, *config.FakeClock) {
	t.Helper()

	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo"), config.WithClock(clock))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{PubSub: cloud.PubSub}))
	t.Cleanup(ts.Close)

	svc, err := pubsubv1.NewService(context.Background(), option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	return svc, clock
}

func text(s string) *pubsubv1.PubsubMessage {
	return &pubsubv1.PubsubMessage{Data: base64.StdEncoding.EncodeToString([]byte(s))}
}

func pullData(t *testing.T, svc *pubsubv1.Service, sub string) (data, ackIDs []string) {
	t.Helper()

	for _, m := range pull(t, svc, sub, 100).ReceivedMessages {
		raw, _ := base64.StdEncoding.DecodeString(m.Message.Data)
		data = append(data, string(raw))
		ackIDs = append(ackIDs, m.AckId)
	}

	return data, ackIDs
}

func wantData(t *testing.T, svc *pubsubv1.Service, sub, want string) []string {
	t.Helper()

	data, ids := pullData(t, svc, sub)
	if got := strings.Join(data, ","); got != want {
		t.Fatalf("pull %s = %q, want %q", sub, got, want)
	}

	return ids
}

func ack(t *testing.T, svc *pubsubv1.Service, sub string, ids []string) {
	t.Helper()

	if _, err := svc.Projects.Subscriptions.Acknowledge(sub, &pubsubv1.AcknowledgeRequest{AckIds: ids}).Do(); err != nil {
		t.Fatalf("Acknowledge: %v", err)
	}
}

func seekTime(t *testing.T, svc *pubsubv1.Service, sub string, at time.Time) {
	t.Helper()

	if _, err := svc.Projects.Subscriptions.Seek(sub, &pubsubv1.SeekRequest{Time: at.Format(time.RFC3339Nano)}).Do(); err != nil {
		t.Fatalf("Seek: %v", err)
	}
}

// Unacked messages older than the subscription's retention are discarded, and a
// seek back replays acked messages only when they were retained.
// https://cloud.google.com/pubsub/docs/replay-overview
func TestSDKPubSubRetention(t *testing.T) {
	tests := []struct {
		name      string
		topicRet  string
		retain    bool
		advance   time.Duration
		wantAfter string
	}{
		{name: "acked not retained", wantAfter: ""},
		{name: "retain acked", retain: true, wantAfter: "one"},
		{name: "topic retention", topicRet: "3600s", wantAfter: "one"},
		{name: "retain acked expired", retain: true, advance: time.Hour, wantAfter: ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc, clock := newClockedService(t)
			start := clock.Now()

			if _, err := svc.Projects.Topics.Create(retTopic, &pubsubv1.Topic{MessageRetentionDuration: tc.topicRet}).Do(); err != nil {
				t.Fatalf("create topic: %v", err)
			}

			mustSub(t, svc, retSub, &pubsubv1.Subscription{
				Topic: retTopic, RetainAckedMessages: tc.retain, MessageRetentionDuration: "600s",
			})
			publish(t, svc, retTopic, text("one"))
			ack(t, svc, retSub, wantData(t, svc, retSub, "one"))
			clock.Advance(tc.advance)
			seekTime(t, svc, retSub, start)
			wantData(t, svc, retSub, tc.wantAfter)
		})
	}
}

func TestSDKPubSubBacklogExpires(t *testing.T) {
	svc, clock := newClockedService(t)

	mustTopic(t, svc, retTopic)
	mustSub(t, svc, retSub, &pubsubv1.Subscription{Topic: retTopic, MessageRetentionDuration: "600s"})
	publish(t, svc, retTopic, text("old"))
	clock.Advance(11 * time.Minute)
	publish(t, svc, retTopic, text("new"))
	wantData(t, svc, retSub, "new")
}

// A snapshot lives 7 days minus the age of the oldest unacked message and
// cannot be created with less than an hour left.
func TestSDKPubSubSnapshotLifetime(t *testing.T) {
	svc, clock := newClockedService(t)
	req := &pubsubv1.CreateSnapshotRequest{Subscription: retSub}

	mustTopic(t, svc, retTopic)
	mustSub(t, svc, retSub, &pubsubv1.Subscription{Topic: retTopic, MessageRetentionDuration: "2678400s"})
	publish(t, svc, retTopic, text("one"))
	clock.Advance(24 * time.Hour)

	snap, err := svc.Projects.Snapshots.Create("projects/demo/snapshots/snap-one", req).Do()
	if err != nil {
		t.Fatalf("create snapshot: %v", err)
	}

	if want := clock.Now().Add(6 * 24 * time.Hour).Format(time.RFC3339Nano); snap.ExpireTime != want {
		t.Fatalf("expireTime = %s, want %s", snap.ExpireTime, want)
	}

	clock.Advance(6 * 24 * time.Hour)
	_, err = svc.Projects.Snapshots.Create("projects/demo/snapshots/snap-two", req).Do()
	requireStatus(t, err, http.StatusBadRequest, "snapshot of an old backlog")

	clock.Advance(time.Second)
	_, err = svc.Projects.Snapshots.Get("projects/demo/snapshots/snap-one").Do()
	requireStatus(t, err, http.StatusNotFound, "expired snapshot")
}

func TestSDKPubSubSeekSnapshotOtherTopic(t *testing.T) {
	svc := newSDKService(t)

	mustTopic(t, svc, retTopic)
	mustTopic(t, svc, retTopic+"-two")
	mustSub(t, svc, retSub, &pubsubv1.Subscription{Topic: retTopic})
	mustSub(t, svc, retSub+"-two", &pubsubv1.Subscription{Topic: retTopic + "-two"})

	name := "projects/demo/snapshots/snap-one"
	if _, err := svc.Projects.Snapshots.Create(name, &pubsubv1.CreateSnapshotRequest{Subscription: retSub}).Do(); err != nil {
		t.Fatalf("create snapshot: %v", err)
	}

	_, err := svc.Projects.Subscriptions.Seek(retSub+"-two", &pubsubv1.SeekRequest{Snapshot: name}).Do()
	requireStatus(t, err, http.StatusBadRequest, "seek to another topic's snapshot")
}

// A topic recreated under a deleted topic's name does not reattach the old
// subscription.
func TestSDKPubSubRecreatedTopicDoesNotReattach(t *testing.T) {
	svc := newSDKService(t)

	mustTopic(t, svc, retTopic)
	mustSub(t, svc, retSub, &pubsubv1.Subscription{Topic: retTopic})
	publish(t, svc, retTopic, text("before"))

	if _, err := svc.Projects.Topics.Delete(retTopic).Do(); err != nil {
		t.Fatalf("delete: %v", err)
	}

	mustTopic(t, svc, retTopic)
	publish(t, svc, retTopic, text("after"))
	wantData(t, svc, retSub, "before")

	list, err := svc.Projects.Topics.Subscriptions.List(retTopic).Do()
	if err != nil || len(list.Subscriptions) != 0 {
		t.Fatalf("subscriptions = %v, %v; want none", list, err)
	}
}

// A topic recreated under a deleted topic's name does not list the old topic's
// snapshots, and its subscriptions cannot seek to them. The old subscription
// still can, also after a restore.
func TestSDKPubSubRecreatedTopicHasNoSnapshots(t *testing.T) {
	const (
		topic  = "projects/p-a/topics/reborn"
		oldSub = "projects/p-a/subscriptions/reborn-old"
		newSub = "projects/p-a/subscriptions/reborn-new"
		before = "projects/p-a/snapshots/before-delete"
		after  = "projects/p-a/snapshots/after-delete"
		fresh  = "projects/p-a/snapshots/fresh"
	)

	cloud := cloudemu.NewGCP(config.WithGCPProjects("p-a", "p-b"))
	svc := sdkServiceFor(t, cloud)

	create := func(name, sub string) {
		if _, err := svc.Projects.Snapshots.Create(name, &pubsubv1.CreateSnapshotRequest{Subscription: sub}).Do(); err != nil {
			t.Fatalf("create snapshot %s: %v", name, err)
		}
	}
	seek := func(sub, snap string) error {
		_, err := svc.Projects.Subscriptions.Seek(sub, &pubsubv1.SeekRequest{Snapshot: snap}).Do()

		return err
	}

	mustTopic(t, svc, topic)
	mustSub(t, svc, oldSub, &pubsubv1.Subscription{Topic: topic})
	publish(t, svc, topic, text("old"))
	create(before, oldSub)

	if _, err := svc.Projects.Topics.Delete(topic).Do(); err != nil {
		t.Fatalf("delete topic: %v", err)
	}

	mustTopic(t, svc, topic)
	mustSub(t, svc, newSub, &pubsubv1.Subscription{Topic: topic})
	create(after, oldSub)
	create(fresh, newSub)

	state, err := snapshottest.Take(context.Background(), cloud.PubSub, snapshot.Options{})
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	if err = cloud.PubSub.Restore(context.Background(), state); err != nil {
		t.Fatalf("import: %v", err)
	}

	list, err := svc.Projects.Topics.Snapshots.List(topic).Do()
	if err != nil || len(list.Snapshots) != 1 || list.Snapshots[0] != fresh {
		t.Fatalf("snapshots of the recreated topic = %+v, %v; want only %s", list, err, fresh)
	}

	all, err := svc.Projects.Snapshots.List("projects/p-a").Do()
	if err != nil || len(all.Snapshots) != 3 {
		t.Fatalf("project snapshots = %+v, %v; want all 3 kept", all, err)
	}

	requireStatus(t, seek(newSub, before), http.StatusBadRequest, "seek to the deleted topic's snapshot")
	ack(t, svc, oldSub, wantData(t, svc, oldSub, "old"))

	if err = seek(oldSub, before); err != nil {
		t.Fatalf("seek the old subscription: %v", err)
	}

	wantData(t, svc, oldSub, "old")
}

// snapshots.patch changes only the masked fields, keeps the snapshot within its
// 7 day maximum lifetime, and an updated expireTime takes effect.
// https://cloud.google.com/pubsub/docs/replay-overview
func TestSDKPubSubPatchSnapshot(t *testing.T) {
	svc, clock := newClockedService(t)
	snapshots := svc.Projects.Snapshots

	const name = "projects/demo/snapshots/patched"

	mustTopic(t, svc, retTopic)
	mustSub(t, svc, retSub, &pubsubv1.Subscription{Topic: retTopic})

	created, err := snapshots.Create(name, &pubsubv1.CreateSnapshotRequest{Subscription: retSub}).Do()
	if err != nil {
		t.Fatalf("create snapshot: %v", err)
	}

	patch := func(mask string, snap *pubsubv1.Snapshot) (*pubsubv1.Snapshot, error) {
		return snapshots.Patch(name, &pubsubv1.UpdateSnapshotRequest{Snapshot: snap, UpdateMask: mask}).Do()
	}
	at := func(d time.Duration) string { return clock.Now().Add(d).Format(time.RFC3339Nano) }

	got, err := patch("labels", &pubsubv1.Snapshot{Labels: map[string]string{"a": "b"}, ExpireTime: at(time.Hour)})
	if err != nil || got.Labels["a"] != "b" || got.ExpireTime != created.ExpireTime || got.Topic != retTopic || got.Name != name {
		t.Fatalf("patch labels = %+v, %v; want only the labels changed", got, err)
	}

	for what, tc := range map[string]struct {
		mask string
		snap pubsubv1.Snapshot
	}{
		"no mask":               {"", pubsubv1.Snapshot{Labels: map[string]string{"a": "c"}}},
		"unknown field":         {"noSuchField", pubsubv1.Snapshot{}},
		"topic":                 {"labels,topic", pubsubv1.Snapshot{Topic: retTopic}},
		"name":                  {"labels,name", pubsubv1.Snapshot{Name: name}},
		"bad label":             {"labels", pubsubv1.Snapshot{Labels: map[string]string{"Bad": "x"}}},
		"bad expireTime":        {"expireTime", pubsubv1.Snapshot{ExpireTime: "tomorrow"}},
		"missing expireTime":    {"labels,expireTime", pubsubv1.Snapshot{}},
		"expireTime over 7 day": {"expireTime", pubsubv1.Snapshot{ExpireTime: at(7*24*time.Hour + time.Second)}},
	} {
		_, err := patch(tc.mask, &tc.snap)
		requireStatus(t, err, http.StatusBadRequest, what)
	}

	want := at(2 * time.Hour)

	got, err = patch("expire_time", &pubsubv1.Snapshot{ExpireTime: want})
	if err != nil || got.ExpireTime != want || got.Labels["a"] != "b" {
		t.Fatalf("patch expire_time = %+v, %v; want expireTime %s and the labels kept", got, err, want)
	}

	clock.Advance(2*time.Hour + time.Second)

	_, err = snapshots.Get(name).Do()
	requireStatus(t, err, http.StatusNotFound, "get after the updated expireTime")

	_, err = patch("labels", &pubsubv1.Snapshot{})
	requireStatus(t, err, http.StatusNotFound, "patch an expired snapshot")
}
