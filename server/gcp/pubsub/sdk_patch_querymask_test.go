package pubsub_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	"google.golang.org/api/option"
	pubsubv1 "google.golang.org/api/pubsub/v1"
)

// newRawServer returns a running wire server plus its base URL for tests that
// must craft raw HTTP requests (terraform/gcloud send updateMask as a query
// parameter, which the typed Go SDK cannot express).
func newRawServer(t *testing.T) (*httptest.Server, *pubsubv1.Service) {
	t.Helper()

	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo", "bare", "empty"))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{PubSub: cloud.PubSub}))
	t.Cleanup(ts.Close)

	svc, err := pubsubv1.NewService(context.Background(),
		option.WithEndpoint(ts.URL),
		option.WithoutAuthentication(),
	)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	return ts, svc
}

// rawPatch issues a PATCH with the updateMask supplied ONLY as a query
// parameter (never in the body), exactly how terraform and gcloud drive
// Pub/Sub subscriptions.patch / topics.patch.
func rawPatch(t *testing.T, url, body string) *http.Response {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(),
		http.MethodPatch, url, bytes.NewBufferString(body))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PATCH: %v", err)
	}

	return resp
}

// TestPubSubSubscriptionPatchQueryMask guards that subscriptions.patch honors an
// updateMask carried as a query parameter (terraform/gcloud style) with no mask
// in the JSON body. Without the fix the mask is empty and the server returns
// 400 "updateMask must be specified and non-empty", breaking terraform updates.
func TestPubSubSubscriptionPatchQueryMask(t *testing.T) {
	ts, svc := newRawServer(t)
	ctx := context.Background()

	mustTopic(t, svc, "projects/demo/topics/gcsq")
	mustSub(t, svc, "projects/demo/subscriptions/gcsq-sub", &pubsubv1.Subscription{
		Topic:              "projects/demo/topics/gcsq",
		AckDeadlineSeconds: 20,
		CloudStorageConfig: &pubsubv1.CloudStorageConfig{
			Bucket:         "my-bucket",
			FilenamePrefix: "old-",
		},
	})

	// terraform-style update: mask only in the query string, config in the body.
	url := ts.URL + "/v1/projects/demo/subscriptions/gcsq-sub?alt=json&updateMask=cloudStorageConfig"
	body := `{"subscription":{"cloudStorageConfig":{"bucket":"my-bucket","filenamePrefix":"new-"}}}`

	resp := rawPatch(t, url, body)
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("PATCH status = %d, want 200; body=%s", resp.StatusCode, b)
	}

	got, err := svc.Projects.Subscriptions.Get("projects/demo/subscriptions/gcsq-sub").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.CloudStorageConfig == nil || got.CloudStorageConfig.FilenamePrefix != "new-" {
		t.Fatalf("cloudStorageConfig.filenamePrefix after query-mask patch = %+v, want new-", got.CloudStorageConfig)
	}

	// Sibling field not named by the mask must be untouched.
	if got.AckDeadlineSeconds != 20 {
		t.Errorf("ackDeadlineSeconds = %d, want 20 (untouched sibling)", got.AckDeadlineSeconds)
	}
}

// TestPubSubTopicPatchQueryMask guards the same query-param updateMask path for
// topics.patch (google_pubsub_topic labels update).
func TestPubSubTopicPatchQueryMask(t *testing.T) {
	ts, svc := newRawServer(t)
	ctx := context.Background()

	if _, err := svc.Projects.Topics.Create("projects/demo/topics/tq-id",
		&pubsubv1.Topic{Labels: map[string]string{"env": "old", "keep": "yes"}}).Context(ctx).Do(); err != nil {
		t.Fatalf("Topic.Create: %v", err)
	}

	url := ts.URL + "/v1/projects/demo/topics/tq-id?alt=json&updateMask=labels"
	body := `{"topic":{"labels":{"env":"new","keep":"yes"}}}`

	resp := rawPatch(t, url, body)
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("PATCH status = %d, want 200; body=%s", resp.StatusCode, b)
	}

	got, err := svc.Projects.Topics.Get("projects/demo/topics/tq-id").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.Labels["env"] != "new" {
		t.Errorf("labels[env] = %q after query-mask patch, want new", got.Labels["env"])
	}

	if got.Labels["keep"] != "yes" {
		t.Errorf("labels[keep] = %q, want yes (untouched sibling)", got.Labels["keep"])
	}
}

// TestPubSubSubscriptionPatchEmptyMask guards that a PATCH with neither a body
// nor a query updateMask still returns 400, matching real Pub/Sub.
func TestPubSubSubscriptionPatchEmptyMask(t *testing.T) {
	ts, svc := newRawServer(t)

	mustTopic(t, svc, "projects/demo/topics/em-id")
	mustSub(t, svc, "projects/demo/subscriptions/em-sub", &pubsubv1.Subscription{
		Topic: "projects/demo/topics/em-id",
	})

	url := ts.URL + "/v1/projects/demo/subscriptions/em-sub?alt=json"
	body := `{"subscription":{"ackDeadlineSeconds":30}}`

	resp := rawPatch(t, url, body)
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusBadRequest {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("PATCH with no mask status = %d, want 400; body=%s", resp.StatusCode, b)
	}

	b, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(b), "updateMask") {
		t.Errorf("empty-mask 400 body = %s, want mention of updateMask", b)
	}
}

// TestPubSubPatchSnakeCaseMask guards that updateMask paths may use the proto
// field names, and that the fields they name are validated and updated.
func TestPubSubPatchSnakeCaseMask(t *testing.T) {
	svc := newSDKService(t)
	mustTopic(t, svc, retTopic)
	mustSub(t, svc, retSub, &pubsubv1.Subscription{Topic: retTopic, AckDeadlineSeconds: 20})

	sub, err := svc.Projects.Subscriptions.Patch(retSub, &pubsubv1.UpdateSubscriptionRequest{
		Subscription: &pubsubv1.Subscription{AckDeadlineSeconds: 50, RetainAckedMessages: true},
		UpdateMask:   "ack_deadline_seconds, retain_acked_messages",
	}).Do()
	if err != nil || sub.AckDeadlineSeconds != 50 || !sub.RetainAckedMessages {
		t.Fatalf("patch subscription = %+v, %v; want ackDeadlineSeconds 50 and retainAckedMessages", sub, err)
	}

	topic, err := svc.Projects.Topics.Patch(retTopic, &pubsubv1.UpdateTopicRequest{
		Topic: &pubsubv1.Topic{MessageRetentionDuration: "7200s"}, UpdateMask: "message_retention_duration",
	}).Do()
	if err != nil || topic.MessageRetentionDuration != "7200s" {
		t.Fatalf("patch topic = %+v, %v; want messageRetentionDuration 7200s", topic, err)
	}

	_, err = svc.Projects.Subscriptions.Patch(retSub, &pubsubv1.UpdateSubscriptionRequest{
		Subscription: &pubsubv1.Subscription{AckDeadlineSeconds: 5}, UpdateMask: "ack_deadline_seconds",
	}).Do()
	requireStatus(t, err, http.StatusBadRequest, "ack_deadline_seconds out of range")

	_, err = svc.Projects.Topics.Patch(retTopic, &pubsubv1.UpdateTopicRequest{
		Topic: &pubsubv1.Topic{MessageRetentionDuration: "1s"}, UpdateMask: "message_retention_duration",
	}).Do()
	requireStatus(t, err, http.StatusBadRequest, "message_retention_duration out of range")
}

// TestPubSubPatchUnknownMaskPath guards that a mask path that is not a field of
// the resource is rejected by name, while every field the SDK knows is accepted.
func TestPubSubPatchUnknownMaskPath(t *testing.T) {
	svc := newSDKService(t)
	mustTopic(t, svc, retTopic)
	mustSub(t, svc, retSub, &pubsubv1.Subscription{Topic: retTopic, AckDeadlineSeconds: 20})

	const snap = "projects/demo/snapshots/masked"
	if _, err := svc.Projects.Snapshots.Create(snap, &pubsubv1.CreateSnapshotRequest{Subscription: retSub}).Do(); err != nil {
		t.Fatalf("create snapshot: %v", err)
	}

	patchTopic := func(mask string) error {
		_, err := svc.Projects.Topics.Patch(retTopic,
			&pubsubv1.UpdateTopicRequest{Topic: &pubsubv1.Topic{}, UpdateMask: mask}).Do()

		return err
	}
	patchSub := func(mask string) error {
		_, err := svc.Projects.Subscriptions.Patch(retSub, &pubsubv1.UpdateSubscriptionRequest{
			Subscription: &pubsubv1.Subscription{AckDeadlineSeconds: 30}, UpdateMask: mask,
		}).Do()

		return err
	}

	patchSnap := func(mask string) error {
		_, err := svc.Projects.Snapshots.Patch(snap,
			&pubsubv1.UpdateSnapshotRequest{Snapshot: &pubsubv1.Snapshot{}, UpdateMask: mask}).Do()

		return err
	}

	for name, patch := range map[string]func(string) error{
		"topic": patchTopic, "subscription": patchSub, "snapshot": patchSnap,
	} {
		for _, path := range []string{"no_such_field", "noSuchField.child", "*"} {
			err := patch("labels," + path)
			requireStatus(t, err, http.StatusBadRequest, name+" mask "+path)

			if !strings.Contains(err.Error(), "'"+path+"'") {
				t.Errorf("%s mask %s: error %v does not name the path", name, path, err)
			}
		}
	}

	for _, path := range []string{
		"pushConfig.pushEndpoint", "pushConfig.noSuch", "retryPolicy.minimumBackoff", "expirationPolicy.ttl",
	} {
		err := patchSub(path)
		requireStatus(t, err, http.StatusBadRequest, "subscription dotted mask "+path)
	}

	assertKnownFields(t, reflect.TypeOf(pubsubv1.Topic{}), patchTopic)
	assertKnownFields(t, reflect.TypeOf(pubsubv1.Subscription{}), patchSub)
	assertKnownFields(t, reflect.TypeOf(pubsubv1.Snapshot{}), patchSnap)
}

// assertKnownFields patches every field of an SDK resource type and fails when
// one is reported as unknown.
func assertKnownFields(t *testing.T, typ reflect.Type, patch func(mask string) error) {
	t.Helper()

	for i := range typ.NumField() {
		field, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
		if field == "" || field == "-" {
			continue
		}

		if err := patch(field); err != nil && strings.Contains(err.Error(), "not a known") {
			t.Errorf("%s field %s: %v", typ.Name(), field, err)
		}
	}
}
