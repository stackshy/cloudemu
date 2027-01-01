package pubsub_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/api/option"
	pubsubv1 "google.golang.org/api/pubsub/v1"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	gcpprovider "github.com/stackshy/cloudemu/v2/providers/gcp"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func sdkServiceFor(t *testing.T, cloud *gcpprovider.Provider) *pubsubv1.Service {
	t.Helper()

	ts := httptest.NewServer(gcpserver.NewFromProvider(cloud))
	t.Cleanup(ts.Close)

	svc, err := pubsubv1.NewService(context.Background(),
		option.WithEndpoint(ts.URL), option.WithoutAuthentication(), option.WithHTTPClient(ts.Client()))
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	return svc
}

// TestPubSubTopicAndSchemaAfterRestore reads topics and schemas with the SDK
// from a provider that was restored from a snapshot. The topic an SDK client
// patched is the one the library reads too.
func TestPubSubTopicAndSchemaAfterRestore(t *testing.T) {
	const (
		topicRes  = "projects/demo/topics/orders"
		schemaRes = "projects/demo/schemas/order"
		avroDef   = `{"type":"record","name":"Order","fields":[{"name":"id","type":"string"}]}`
	)

	ctx := context.Background()
	src := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	svc := sdkServiceFor(t, src)

	made, err := svc.Projects.Schemas.Create("projects/demo", &pubsubv1.Schema{Type: "AVRO", Definition: avroDef}).
		SchemaId("order").Context(ctx).Do()
	if err != nil {
		t.Fatalf("create schema: %v", err)
	}

	second, err := svc.Projects.Schemas.Commit(schemaRes, &pubsubv1.CommitSchemaRequest{
		Schema: &pubsubv1.Schema{Type: "AVRO", Definition: `"string"`},
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("commit schema: %v", err)
	}

	if _, err = svc.Projects.Topics.Create(topicRes, &pubsubv1.Topic{
		Labels:                   map[string]string{"env": "dev"},
		MessageRetentionDuration: "600s",
		SchemaSettings:           &pubsubv1.SchemaSettings{Schema: schemaRes, Encoding: "JSON", LastRevisionId: made.RevisionId},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("create topic: %v", err)
	}

	if _, err = svc.Projects.Topics.Patch(topicRes, &pubsubv1.UpdateTopicRequest{
		Topic: &pubsubv1.Topic{Labels: map[string]string{"env": "prod"}}, UpdateMask: "labels",
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("patch topic: %v", err)
	}

	seg, err := snapshottest.Take(ctx, src.PubSub, snapshot.Options{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	dst := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	svc = sdkServiceFor(t, dst)

	if err = dst.PubSub.Restore(ctx, seg); err != nil {
		t.Fatalf("restore: %v", err)
	}

	topic, err := svc.Projects.Topics.Get(topicRes).Context(ctx).Do()
	if err != nil {
		t.Fatalf("get topic: %v", err)
	}

	if topic.Labels["env"] != "prod" || topic.MessageRetentionDuration != "600s" || topic.SchemaSettings == nil ||
		topic.SchemaSettings.Schema != schemaRes || topic.SchemaSettings.LastRevisionId != made.RevisionId {
		t.Errorf("topic after restore = %+v settings %+v", topic, topic.SchemaSettings)
	}

	got, err := svc.Projects.Schemas.Get(schemaRes + "@" + made.RevisionId).View("FULL").Context(ctx).Do()
	if err != nil || got.Definition != avroDef {
		t.Errorf("first revision after restore = %+v, %v", got, err)
	}

	revs, err := svc.Projects.Schemas.ListRevisions(schemaRes).Context(ctx).Do()
	if err != nil || len(revs.Schemas) != 2 || revs.Schemas[0].RevisionId != second.RevisionId {
		t.Errorf("revisions after restore = %+v, %v", revs, err)
	}

	for data, ok := range map[string]bool{`{"id":"7"}`: true, `"a string"`: false} {
		_, err = svc.Projects.Topics.Publish(topicRes, &pubsubv1.PublishRequest{
			Messages: []*pubsubv1.PubsubMessage{{Data: base64.StdEncoding.EncodeToString([]byte(data))}},
		}).Context(ctx).Do()
		if (err == nil) != ok {
			t.Errorf("publish %s after restore: %v", data, err)
		}
	}

	queues, err := dst.PubSub.ListQueues(scope.WithProject(ctx, "demo"), "")
	if err != nil || len(queues) != 1 || queues[0].Tags["env"] != "prod" {
		t.Errorf("library view = %+v, %v; want the patched label", queues, err)
	}
}

// TestPubSubAckAfterRestore pulls and acknowledges with the SDK on a provider
// that went back to an older snapshot. An ack id handed out before the restore,
// also one from after the snapshot, names no message after it, so an open
// message is delivered again.
func TestPubSubAckAfterRestore(t *testing.T) {
	const (
		topicRes = "projects/demo/topics/orders"
		subRes   = "projects/demo/subscriptions/worker"
	)

	ctx := context.Background()
	src := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	svc := sdkServiceFor(t, src)

	mustTopic(t, svc, topicRes)
	mustSub(t, svc, subRes, &pubsubv1.Subscription{Topic: topicRes})
	publish(t, svc, topicRes, text("done"), text("open"))

	_, ids := pullData(t, svc, subRes)
	if len(ids) != 2 {
		t.Fatalf("pulled %d messages, want 2", len(ids))
	}

	ack(t, svc, subRes, ids[:1])

	seg, err := snapshottest.Take(ctx, src.PubSub, snapshot.Options{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	publish(t, svc, topicRes, text("later"))

	ids = append(ids, wantData(t, svc, subRes, "later")...)

	dst := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	if err = dst.PubSub.Restore(ctx, seg); err != nil {
		t.Fatalf("restore: %v", err)
	}

	svc = sdkServiceFor(t, dst)

	data, newIDs := pullData(t, svc, subRes)
	if len(data) != 1 || data[0] != "open" || slices.Contains(ids, newIDs[0]) {
		t.Fatalf("after restore pulled %v with %v, want open under an id not in %v", data, newIDs, ids)
	}

	ack(t, svc, subRes, ids)

	if _, err = svc.Projects.Subscriptions.ModifyAckDeadline(subRes, &pubsubv1.ModifyAckDeadlineRequest{
		AckIds: newIDs, ForceSendFields: []string{"AckDeadlineSeconds"},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("return the message: %v", err)
	}

	again := wantData(t, svc, subRes, "open")
	ack(t, svc, subRes, again)
	wantData(t, svc, subRes, "")
}

// TestPubSubSeekAfterRestore seeks with the SDK, on a provider restored from a
// saved state, to a snapshot taken before.
func TestPubSubSeekAfterRestore(t *testing.T) {
	const (
		topicRes = "projects/demo/topics/orders"
		subRes   = "projects/demo/subscriptions/worker"
		snapRes  = "projects/demo/snapshots/before"
	)

	ctx := context.Background()
	src := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	svc := sdkServiceFor(t, src)

	mustTopic(t, svc, topicRes)
	mustSub(t, svc, subRes, &pubsubv1.Subscription{Topic: topicRes})
	publish(t, svc, topicRes, text("replayed"))

	made, err := svc.Projects.Snapshots.Create(snapRes, &pubsubv1.CreateSnapshotRequest{
		Subscription: subRes, Labels: map[string]string{"env": "prod"},
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("create snapshot: %v", err)
	}

	ack(t, svc, subRes, wantData(t, svc, subRes, "replayed"))

	seg, err := snapshottest.Take(ctx, src.PubSub, snapshot.Options{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	dst := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	if err = dst.PubSub.Restore(ctx, seg); err != nil {
		t.Fatalf("restore: %v", err)
	}

	if list, err := dst.PubSub.ListSnapshots(scope.WithProject(ctx, "demo")); err != nil || len(list) != 1 {
		t.Errorf("library view = %+v, %v; want the snapshot", list, err)
	}

	svc = sdkServiceFor(t, dst)

	got, err := svc.Projects.Snapshots.Get(snapRes).Context(ctx).Do()
	if err != nil || got.Topic != topicRes || got.ExpireTime != made.ExpireTime || got.Labels["env"] != "prod" {
		t.Errorf("snapshot after restore = %+v, %v; want %+v", got, err, made)
	}

	wantData(t, svc, subRes, "")

	if _, err = svc.Projects.Subscriptions.Seek(subRes, &pubsubv1.SeekRequest{Snapshot: snapRes}).Context(ctx).Do(); err != nil {
		t.Fatalf("seek: %v", err)
	}

	wantData(t, svc, subRes, "replayed")
}

// TestPubSubDeadLetterAfterRestore restores a provider while a message has one
// delivery attempt left. The next failure moves it to the dead letter topic,
// whose push subscription gets it, and the filter still applies.
func TestPubSubDeadLetterAfterRestore(t *testing.T) {
	const (
		topicRes = "projects/demo/topics/orders"
		deadRes  = "projects/demo/topics/dead"
		subRes   = "projects/demo/subscriptions/worker"
	)

	ctx := context.Background()
	src := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	svc := sdkServiceFor(t, src)

	pushed := make(chan []byte, 10)
	sink := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		pushed <- b
	}))
	t.Cleanup(sink.Close)

	mustTopic(t, svc, topicRes)
	mustTopic(t, svc, deadRes)
	mustSub(t, svc, subRes, &pubsubv1.Subscription{
		Topic: topicRes, Filter: `attributes.kind = "order"`,
		DeadLetterPolicy: &pubsubv1.DeadLetterPolicy{DeadLetterTopic: deadRes, MaxDeliveryAttempts: 5},
	})
	mustSub(t, svc, "projects/demo/subscriptions/undertaker", &pubsubv1.Subscription{
		Topic: deadRes, PushConfig: &pubsubv1.PushConfig{PushEndpoint: sink.URL},
	})

	poison := text("poison")
	poison.Attributes = map[string]string{"kind": "order"}
	publish(t, svc, topicRes, text("refund"), poison)

	fail := func(attempt int64) {
		t.Helper()

		got := pull(t, svc, subRes, 10).ReceivedMessages
		if len(got) != 1 || got[0].DeliveryAttempt != attempt || got[0].Message.Data != poison.Data {
			t.Fatalf("attempt %d pulled %+v, want the order only", attempt, got)
		}

		nack(t, svc, subRes, got[0].AckId)
	}

	for attempt := int64(1); attempt < 5; attempt++ {
		fail(attempt)
	}

	seg, err := snapshottest.Take(ctx, src.PubSub, snapshot.Options{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	dst := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	svc = sdkServiceFor(t, dst)

	if err = dst.PubSub.Restore(ctx, seg); err != nil {
		t.Fatalf("restore: %v", err)
	}

	fail(5)

	select {
	case b := <-pushed:
		if !strings.Contains(string(b), poison.Data) || !strings.Contains(string(b), `"CloudPubSubDeadLetterSourceDeliveryCount":"5"`) {
			t.Errorf("pushed %s, want the dead letter", b)
		}
	case <-time.After(5 * time.Second):
		t.Error("the dead letter was not pushed")
	}

	if left := pull(t, svc, subRes, 10).ReceivedMessages; len(left) != 0 {
		t.Errorf("source still has %d messages", len(left))
	}
}

// TestPubSubPushAfterRestore publishes with the SDK on a restored provider: its
// push subscription delivers to the endpoint.
func TestPubSubPushAfterRestore(t *testing.T) {
	const topicRes = "projects/demo/topics/orders"

	ctx := context.Background()
	src := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	svc := sdkServiceFor(t, src)

	got := make(chan string, 1)
	endpoint := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		var body pushBody

		_ = json.NewDecoder(r.Body).Decode(&body)
		got <- body.Message.Data
	}))
	t.Cleanup(endpoint.Close)

	mustTopic(t, svc, topicRes)
	mustSub(t, svc, "projects/demo/subscriptions/push", &pubsubv1.Subscription{
		Topic: topicRes, PushConfig: &pubsubv1.PushConfig{PushEndpoint: endpoint.URL},
	})

	seg, err := snapshottest.Take(ctx, src.PubSub, snapshot.Options{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	dst := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	t.Cleanup(func() { _ = dst.Close() })

	if err := dst.PubSub.Restore(ctx, seg); err != nil {
		t.Fatalf("restore: %v", err)
	}

	msg := text("restored")
	publish(t, sdkServiceFor(t, dst), topicRes, msg)

	select {
	case data := <-got:
		if data != msg.Data {
			t.Fatalf("pushed data = %q, want %q", data, msg.Data)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no push after the restore")
	}
}
