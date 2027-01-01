package pubsub_test

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	pubsubv1 "google.golang.org/api/pubsub/v1"
)

// TestSDKPubSubTopicIAM guards topic IAM: getIamPolicy returns a policy with an
// etag, setIamPolicy persists bindings, and testIamPermissions echoes the held
// permissions.
func TestSDKPubSubTopicIAM(t *testing.T) {
	svc := newSDKService(t)
	ctx := context.Background()

	mustTopic(t, svc, "projects/demo/topics/iam")
	const res = "projects/demo/topics/iam"

	pol, err := svc.Projects.Topics.GetIamPolicy(res).Context(ctx).Do()
	if err != nil {
		t.Fatalf("GetIamPolicy: %v", err)
	}

	if pol.Etag == "" {
		t.Errorf("initial policy etag empty, want non-empty")
	}

	set, err := svc.Projects.Topics.SetIamPolicy(res, &pubsubv1.SetIamPolicyRequest{
		Policy: &pubsubv1.Policy{
			Bindings: []*pubsubv1.Binding{{Role: "roles/pubsub.viewer", Members: []string{"user:a@b.com"}}},
		},
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("SetIamPolicy: %v", err)
	}

	if len(set.Bindings) != 1 || set.Bindings[0].Role != "roles/pubsub.viewer" {
		t.Fatalf("SetIamPolicy bindings not persisted: %+v", set.Bindings)
	}

	got, err := svc.Projects.Topics.GetIamPolicy(res).Context(ctx).Do()
	if err != nil {
		t.Fatalf("GetIamPolicy after set: %v", err)
	}

	if len(got.Bindings) != 1 || got.Bindings[0].Members[0] != "user:a@b.com" {
		t.Fatalf("policy not round-tripped: %+v", got.Bindings)
	}

	test, err := svc.Projects.Topics.TestIamPermissions(res, &pubsubv1.TestIamPermissionsRequest{
		Permissions: []string{"pubsub.topics.publish"},
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("TestIamPermissions: %v", err)
	}

	if len(test.Permissions) != 1 || test.Permissions[0] != "pubsub.topics.publish" {
		t.Fatalf("TestIamPermissions=%v", test.Permissions)
	}
}

// TestSDKPubSubTopicSubscriptionsList guards topics.subscriptions.list: it
// returns the topic's subscription names, not an empty list.
func TestSDKPubSubTopicSubscriptionsList(t *testing.T) {
	svc := newSDKService(t)
	ctx := context.Background()

	mustTopic(t, svc, "projects/demo/topics/lt-id")
	mustSub(t, svc, "projects/demo/subscriptions/ls1", &pubsubv1.Subscription{Topic: "projects/demo/topics/lt-id"})
	mustSub(t, svc, "projects/demo/subscriptions/ls2", &pubsubv1.Subscription{Topic: "projects/demo/topics/lt-id"})

	resp, err := svc.Projects.Topics.Subscriptions.List("projects/demo/topics/lt-id").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Topics.Subscriptions.List: %v", err)
	}

	if len(resp.Subscriptions) != 2 {
		t.Fatalf("listed %d subscriptions, want 2: %v", len(resp.Subscriptions), resp.Subscriptions)
	}

	if !strings.HasSuffix(resp.Subscriptions[0], "/subscriptions/ls1") {
		t.Errorf("subscriptions[0]=%q want .../ls1", resp.Subscriptions[0])
	}
}

// TestSDKPubSubListsOfMissingTopic guards that listing the subscriptions or
// snapshots of a topic that does not exist, or no longer does, is NOT_FOUND.
func TestSDKPubSubListsOfMissingTopic(t *testing.T) {
	svc := newSDKService(t)

	const deleted = "projects/demo/topics/deleted-topic"

	mustTopic(t, svc, deleted)
	mustSub(t, svc, retSub, &pubsubv1.Subscription{Topic: deleted})

	list := func(topic string) (subsErr, snapsErr error) {
		_, subsErr = svc.Projects.Topics.Subscriptions.List(topic).Do()
		_, snapsErr = svc.Projects.Topics.Snapshots.List(topic).Do()

		return subsErr, snapsErr
	}

	if subsErr, snapsErr := list(deleted); subsErr != nil || snapsErr != nil {
		t.Fatalf("lists of an existing topic: %v, %v", subsErr, snapsErr)
	}

	if _, err := svc.Projects.Topics.Delete(deleted).Do(); err != nil {
		t.Fatalf("delete topic: %v", err)
	}

	for _, topic := range []string{deleted, "projects/demo/topics/never-created", "projects/other/topics/deleted-topic"} {
		subsErr, snapsErr := list(topic)
		requireStatus(t, subsErr, http.StatusNotFound, "subscriptions of "+topic)
		requireStatus(t, snapsErr, http.StatusNotFound, "snapshots of "+topic)
	}
}

// TestSDKPubSubListPagination guards pageSize/pageToken + nextPageToken on
// topics.list.
func TestSDKPubSubListPagination(t *testing.T) {
	svc := newSDKService(t)
	ctx := context.Background()

	for i := range 5 {
		mustTopic(t, svc, fmt.Sprintf("projects/demo/topics/pg%d", i))
	}

	first, err := svc.Projects.Topics.List("projects/demo").PageSize(2).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Topics.List page 1: %v", err)
	}

	if len(first.Topics) != 2 {
		t.Fatalf("page 1 returned %d topics, want 2", len(first.Topics))
	}

	if first.NextPageToken == "" {
		t.Fatal("page 1 nextPageToken empty, want a continuation token")
	}

	seen := len(first.Topics)
	token := first.NextPageToken

	for token != "" {
		page, perr := svc.Projects.Topics.List("projects/demo").PageSize(2).PageToken(token).Context(ctx).Do()
		if perr != nil {
			t.Fatalf("Topics.List page: %v", perr)
		}

		seen += len(page.Topics)
		token = page.NextPageToken
	}

	if seen != 5 {
		t.Fatalf("paged through %d topics, want 5", seen)
	}
}

// TestSDKPubSubModifyPushConfig guards subscriptions.modifyPushConfig.
func TestSDKPubSubModifyPushConfig(t *testing.T) {
	svc := newSDKService(t)
	ctx := context.Background()

	mustTopic(t, svc, "projects/demo/topics/mpc")
	mustSub(t, svc, "projects/demo/subscriptions/mpc", &pubsubv1.Subscription{Topic: "projects/demo/topics/mpc"})

	if _, err := svc.Projects.Subscriptions.ModifyPushConfig("projects/demo/subscriptions/mpc",
		&pubsubv1.ModifyPushConfigRequest{
			PushConfig: &pubsubv1.PushConfig{PushEndpoint: "https://example.com/hook"},
		}).Context(ctx).Do(); err != nil {
		t.Fatalf("ModifyPushConfig: %v", err)
	}

	got, err := svc.Projects.Subscriptions.Get("projects/demo/subscriptions/mpc").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.PushConfig == nil || got.PushConfig.PushEndpoint != "https://example.com/hook" {
		t.Fatalf("push config not applied: %+v", got.PushConfig)
	}
}

// TestSDKPubSubSnapshotsAndSeek guards snapshot CRUD plus seek-to-snapshot and
// seek-to-time replay.
func TestSDKPubSubSnapshotsAndSeek(t *testing.T) {
	svc := newSDKService(t)
	ctx := context.Background()

	mustTopic(t, svc, "projects/demo/topics/sk-id")
	mustSub(t, svc, "projects/demo/subscriptions/sk-id", &pubsubv1.Subscription{Topic: "projects/demo/topics/sk-id"})

	// Snapshot the empty backlog, then publish + consume a message.
	snap, err := svc.Projects.Snapshots.Create("projects/demo/snapshots/snap1",
		&pubsubv1.CreateSnapshotRequest{Subscription: "projects/demo/subscriptions/sk-id"}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Snapshots.Create: %v", err)
	}

	if !strings.HasSuffix(snap.Topic, "/topics/sk-id") {
		t.Errorf("snapshot topic=%q want .../topics/sk-id", snap.Topic)
	}

	if _, err := svc.Projects.Snapshots.Get("projects/demo/snapshots/snap1").Context(ctx).Do(); err != nil {
		t.Fatalf("Snapshots.Get: %v", err)
	}

	list, err := svc.Projects.Snapshots.List("projects/demo").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Snapshots.List: %v", err)
	}

	if len(list.Snapshots) != 1 {
		t.Fatalf("listed %d snapshots, want 1", len(list.Snapshots))
	}

	publish(t, svc, "projects/demo/topics/sk-id",
		&pubsubv1.PubsubMessage{Data: base64.StdEncoding.EncodeToString([]byte("s"))})

	first := pull(t, svc, "projects/demo/subscriptions/sk-id", 1)
	if len(first.ReceivedMessages) != 1 {
		t.Fatalf("pull got %d, want 1", len(first.ReceivedMessages))
	}

	// Ack it so it would not normally redeliver.
	if _, err := svc.Projects.Subscriptions.Acknowledge("projects/demo/subscriptions/sk-id",
		&pubsubv1.AcknowledgeRequest{AckIds: []string{first.ReceivedMessages[0].AckId}}).Context(ctx).Do(); err != nil {
		t.Fatalf("Acknowledge: %v", err)
	}

	// Seek to the snapshot (empty-backlog cursor): the acked message replays.
	if _, err := svc.Projects.Subscriptions.Seek("projects/demo/subscriptions/sk-id",
		&pubsubv1.SeekRequest{Snapshot: "projects/demo/snapshots/snap1"}).Context(ctx).Do(); err != nil {
		t.Fatalf("Seek(snapshot): %v", err)
	}

	replay := pull(t, svc, "projects/demo/subscriptions/sk-id", 1)
	if len(replay.ReceivedMessages) != 1 {
		t.Fatalf("after seek-to-snapshot, pull got %d, want 1 (replay)", len(replay.ReceivedMessages))
	}

	// Seek to a far-future time marks everything acknowledged: no replay.
	if _, err := svc.Projects.Subscriptions.Seek("projects/demo/subscriptions/sk-id",
		&pubsubv1.SeekRequest{Time: "2999-01-01T00:00:00Z"}).Context(ctx).Do(); err != nil {
		t.Fatalf("Seek(time): %v", err)
	}

	none := pull(t, svc, "projects/demo/subscriptions/sk-id", 1)
	if len(none.ReceivedMessages) != 0 {
		t.Fatalf("after seek-to-future-time, pull got %d, want 0", len(none.ReceivedMessages))
	}

	if _, err := svc.Projects.Snapshots.Delete("projects/demo/snapshots/snap1").Context(ctx).Do(); err != nil {
		t.Fatalf("Snapshots.Delete: %v", err)
	}
}

// TestSDKPubSubListPageSize guards that every list method rejects a negative or
// non-numeric pageSize, and accepts 0 and sizes above the number of items.
func TestSDKPubSubListPageSize(t *testing.T) {
	ts, svc := newRawServer(t)

	mustTopic(t, svc, retTopic)

	for _, id := range []string{"one", "two"} {
		mustSub(t, svc, retSub+id, &pubsubv1.Subscription{Topic: retTopic})

		if _, err := svc.Projects.Snapshots.Create("projects/demo/snapshots/"+id,
			&pubsubv1.CreateSnapshotRequest{Subscription: retSub + id}).Do(); err != nil {
			t.Fatalf("create snapshot: %v", err)
		}
	}

	if _, err := svc.Projects.Schemas.Create("projects/demo",
		&pubsubv1.Schema{Type: "AVRO", Definition: `"string"`}).SchemaId("sized").Do(); err != nil {
		t.Fatalf("create schema: %v", err)
	}

	want := map[string]int{
		"-1": http.StatusBadRequest, "abc": http.StatusBadRequest, "1.5": http.StatusBadRequest,
		"2147483648": http.StatusBadRequest, "": http.StatusOK, "0": http.StatusOK, "5000": http.StatusOK,
	}

	for _, list := range []string{
		"topics", "subscriptions", "snapshots", "schemas", "schemas/sized:listRevisions",
		"topics/ret-topic/subscriptions", "topics/ret-topic/snapshots",
	} {
		for size, code := range want {
			resp := doRequest(t, ts, http.MethodGet, "/v1/projects/demo/"+list+"?pageSize="+size, "")
			body := readBody(t, resp)

			if resp.StatusCode != code {
				t.Errorf("%s pageSize=%q: status %d, want %d; body=%s", list, size, resp.StatusCode, code, body)
			}

			if code == http.StatusBadRequest && (!strings.Contains(body, "INVALID_ARGUMENT") || !strings.Contains(body, "page_size")) {
				t.Errorf("%s pageSize=%q: body=%s, want INVALID_ARGUMENT naming page_size", list, size, body)
			}
		}
	}

	page, err := svc.Projects.Topics.Snapshots.List(retTopic).PageSize(1).Do()
	if err != nil || len(page.Snapshots) != 1 || page.NextPageToken == "" {
		t.Fatalf("topic snapshots page 1 = %+v, %v; want one name and a token", page, err)
	}

	page, err = svc.Projects.Topics.Snapshots.List(retTopic).PageSize(1).PageToken(page.NextPageToken).Do()
	if err != nil || len(page.Snapshots) != 1 || page.NextPageToken != "" {
		t.Fatalf("topic snapshots page 2 = %+v, %v; want the last name", page, err)
	}

	// An empty list is left out of the response.
	mustTopic(t, svc, "projects/bare/topics/none")

	for _, list := range []string{
		"empty/topics", "empty/subscriptions", "empty/snapshots", "empty/schemas",
		"bare/topics/none/subscriptions", "bare/topics/none/snapshots",
	} {
		body := readBody(t, doRequest(t, ts, http.MethodGet, "/v1/projects/"+list, ""))
		if strings.TrimSpace(body) != "{}" {
			t.Errorf("empty %s = %s, want {}", list, body)
		}
	}
}

// TestSDKPubSubTestIamPermissionsMissingResource guards that a resource that
// does not exist grants no permissions, and that the call is not a NOT_FOUND.
func TestSDKPubSubTestIamPermissionsMissingResource(t *testing.T) {
	svc := newSDKService(t)
	req := &pubsubv1.TestIamPermissionsRequest{Permissions: []string{"pubsub.topics.publish"}}

	for kind, call := range map[string]func() (*pubsubv1.TestIamPermissionsResponse, error){
		"topic": func() (*pubsubv1.TestIamPermissionsResponse, error) {
			return svc.Projects.Topics.TestIamPermissions("projects/demo/topics/missing", req).Do()
		},
		"subscription": func() (*pubsubv1.TestIamPermissionsResponse, error) {
			return svc.Projects.Subscriptions.TestIamPermissions("projects/demo/subscriptions/missing", req).Do()
		},
		"snapshot": func() (*pubsubv1.TestIamPermissionsResponse, error) {
			return svc.Projects.Snapshots.TestIamPermissions("projects/demo/snapshots/missing", req).Do()
		},
		"schema": func() (*pubsubv1.TestIamPermissionsResponse, error) {
			return svc.Projects.Schemas.TestIamPermissions("projects/demo/schemas/missing", req).Do()
		},
	} {
		got, err := call()
		if err != nil {
			t.Errorf("%s: %v, want an empty permission set", kind, err)
			continue
		}

		if len(got.Permissions) != 0 {
			t.Errorf("%s: permissions = %v, want none", kind, got.Permissions)
		}
	}
}

// TestSDKPubSubTopicSnapshotsPagination walks topics.snapshots.list one name at
// a time: every snapshot comes back once, in order.
func TestSDKPubSubTopicSnapshotsPagination(t *testing.T) {
	svc := newSDKService(t)

	mustTopic(t, svc, retTopic)
	mustSub(t, svc, retSub, &pubsubv1.Subscription{Topic: retTopic})

	want := []string{"projects/demo/snapshots/pg-1", "projects/demo/snapshots/pg-2", "projects/demo/snapshots/pg-3"}
	for _, name := range []string{want[2], want[0], want[1]} {
		if _, err := svc.Projects.Snapshots.Create(name, &pubsubv1.CreateSnapshotRequest{Subscription: retSub}).Do(); err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
	}

	var got []string

	err := svc.Projects.Topics.Snapshots.List(retTopic).PageSize(1).Pages(context.Background(),
		func(page *pubsubv1.ListTopicSnapshotsResponse) error {
			if len(page.Snapshots) != 1 {
				t.Errorf("page = %v, want one name", page.Snapshots)
			}

			got = append(got, page.Snapshots...)

			return nil
		})
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("paged names = %v, %v; want %v", got, err, want)
	}
}

// TestSDKPubSubSnapshotRequiresSubscription guards that snapshots.create
// without the required subscription is INVALID_ARGUMENT, while one that names a
// missing subscription stays NOT_FOUND.
func TestSDKPubSubSnapshotRequiresSubscription(t *testing.T) {
	svc := newSDKService(t)

	for sub, code := range map[string]int{
		"":                             http.StatusBadRequest,
		"projects/demo/subscriptions/": http.StatusBadRequest,
		"projects/demo/subscriptions/missing-sub": http.StatusNotFound,
	} {
		_, err := svc.Projects.Snapshots.Create("projects/demo/snapshots/no-sub",
			&pubsubv1.CreateSnapshotRequest{Subscription: sub}).Do()
		requireStatus(t, err, code, "snapshot of subscription "+sub)

		if !strings.Contains(err.Error(), "subscription") {
			t.Errorf("subscription %q: error %v does not name the field", sub, err)
		}
	}
}

// TestPubSubSeekTargetIsOneOf guards that seek takes exactly one of time and
// snapshot, and that a rejected seek leaves the backlog alone.
func TestPubSubSeekTargetIsOneOf(t *testing.T) {
	ts, svc := newRawServer(t)

	const snap = "projects/demo/snapshots/target"

	mustTopic(t, svc, retTopic)
	mustSub(t, svc, retSub, &pubsubv1.Subscription{Topic: retTopic})

	if _, err := svc.Projects.Snapshots.Create(snap, &pubsubv1.CreateSnapshotRequest{Subscription: retSub}).Do(); err != nil {
		t.Fatalf("create snapshot: %v", err)
	}

	publish(t, svc, retTopic, text("kept"))

	for _, tc := range []struct {
		body string
		want int
	}{
		{`{"snapshot":"` + snap + `","time":"2999-01-01T00:00:00Z"}`, http.StatusBadRequest},
		{`{"snapshot":"","time":"2999-01-01T00:00:00Z"}`, http.StatusBadRequest},
		{`{}`, http.StatusBadRequest},
		{`{"snapshot":"` + snap + `","time":null}`, http.StatusOK},
		{`{"time":"2000-01-01T00:00:00Z"}`, http.StatusOK},
	} {
		resp := doRequest(t, ts, http.MethodPost, "/v1/"+retSub+":seek", tc.body)
		body := readBody(t, resp)

		if resp.StatusCode != tc.want {
			t.Errorf("seek %s = %d, want %d: %s", tc.body, resp.StatusCode, tc.want, body)
		}

		if tc.want == http.StatusBadRequest && !strings.Contains(body, "INVALID_ARGUMENT") {
			t.Errorf("seek %s: body %s, want INVALID_ARGUMENT", tc.body, body)
		}
	}

	wantData(t, svc, retSub, "kept")
}
