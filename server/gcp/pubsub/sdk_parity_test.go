package pubsub_test

import (
	"context"
	"encoding/base64"
	"net/http"
	"strings"
	"testing"

	"google.golang.org/api/googleapi"
	pubsubv1 "google.golang.org/api/pubsub/v1"
)

func requireStatus(t *testing.T, err error, want int, what string) {
	t.Helper()

	var ge *googleapi.Error
	if err == nil {
		t.Fatalf("%s: succeeded, want HTTP %d", what, want)
	}

	if !asGoogleErr(err, &ge) || ge.Code != want {
		t.Fatalf("%s: err = %v, want HTTP %d", what, err, want)
	}
}

func asGoogleErr(err error, target **googleapi.Error) bool {
	ge, ok := err.(*googleapi.Error) //nolint:errorlint // client returns the concrete type
	if ok {
		*target = ge
	}

	return ok
}

func TestSDKPubSubResourceNameValidation(t *testing.T) {
	svc := newSDKService(t)
	ctx := context.Background()

	for _, id := range []string{"1bad", "goog-x", "Goog-x", "_lead", "has space"} {
		_, err := svc.Projects.Topics.Create("projects/demo/topics/"+id, &pubsubv1.Topic{}).Context(ctx).Do()
		requireStatus(t, err, http.StatusBadRequest, "create topic "+id)
	}

	mustTopic(t, svc, "projects/demo/topics/good-topic.1~+%")

	_, err := svc.Projects.Subscriptions.Create("projects/demo/subscriptions/goog-sub",
		&pubsubv1.Subscription{Topic: "projects/demo/topics/good-topic.1~+%"}).Context(ctx).Do()
	requireStatus(t, err, http.StatusBadRequest, "create subscription goog-sub")

	mustSub(t, svc, "projects/demo/subscriptions/okay-sub", &pubsubv1.Subscription{Topic: "projects/demo/topics/good-topic.1~+%"})

	_, err = svc.Projects.Snapshots.Create("projects/demo/snapshots/1snap", &pubsubv1.CreateSnapshotRequest{
		Subscription: "projects/demo/subscriptions/okay-sub",
	}).Context(ctx).Do()
	requireStatus(t, err, http.StatusBadRequest, "create snapshot 1snap")
}

func TestSDKPubSubPublishValidation(t *testing.T) {
	svc := newSDKService(t)
	ctx := context.Background()
	const topic = "projects/demo/topics/pubval"

	mustTopic(t, svc, topic)

	cases := map[string][]*pubsubv1.PubsubMessage{
		"empty list":       {},
		"no data no attrs": {{}},
		"bad base64":       {{Data: "!!!not-base64!!!"}},
	}

	for name, msgs := range cases {
		_, err := svc.Projects.Topics.Publish(topic, &pubsubv1.PublishRequest{Messages: msgs}).Context(ctx).Do()
		requireStatus(t, err, http.StatusBadRequest, "publish "+name)
	}

	resp, err := svc.Projects.Topics.Publish(topic, &pubsubv1.PublishRequest{Messages: []*pubsubv1.PubsubMessage{
		{Attributes: map[string]string{"k": "v"}},
		{Data: base64.StdEncoding.EncodeToString([]byte("hi"))},
	}}).Context(ctx).Do()
	if err != nil || len(resp.MessageIds) != 2 {
		t.Fatalf("valid publish: resp=%+v err=%v", resp, err)
	}
}

func TestSDKPubSubPullRequiresMaxMessages(t *testing.T) {
	svc := newSDKService(t)
	ctx := context.Background()

	mustTopic(t, svc, "projects/demo/topics/pullmax")
	mustSub(t, svc, "projects/demo/subscriptions/pullmax-s", &pubsubv1.Subscription{Topic: "projects/demo/topics/pullmax"})

	_, err := svc.Projects.Subscriptions.Pull("projects/demo/subscriptions/pullmax-s", &pubsubv1.PullRequest{}).Context(ctx).Do()
	requireStatus(t, err, http.StatusBadRequest, "pull without maxMessages")
}

func TestSDKPubSubSubscriptionDeliveryConfigExclusive(t *testing.T) {
	svc := newSDKService(t)
	ctx := context.Background()

	mustTopic(t, svc, "projects/demo/topics/dcfg")

	_, err := svc.Projects.Subscriptions.Create("projects/demo/subscriptions/dcfg-s", &pubsubv1.Subscription{
		Topic:          "projects/demo/topics/dcfg",
		PushConfig:     &pubsubv1.PushConfig{PushEndpoint: "https://example.com/push"},
		BigqueryConfig: &pubsubv1.BigQueryConfig{Table: "p.d.t"},
	}).Context(ctx).Do()
	requireStatus(t, err, http.StatusBadRequest, "push + bigquery")

	// An empty pushConfig is the pull marker and must stay accepted next to nothing else.
	mustSub(t, svc, "projects/demo/subscriptions/dcfg-pull", &pubsubv1.Subscription{
		Topic: "projects/demo/topics/dcfg", PushConfig: &pubsubv1.PushConfig{},
	})
}

// TestSDKPubSubUpdateDeliveryConfigExclusive guards that neither a patch nor
// modifyPushConfig can add a second delivery config, while switching from one
// to another still works.
func TestSDKPubSubUpdateDeliveryConfigExclusive(t *testing.T) {
	svc := newSDKService(t)
	mustTopic(t, svc, retTopic)

	push := &pubsubv1.PushConfig{PushEndpoint: "https://example.com/push"}
	patch := func(name, mask string, sub *pubsubv1.Subscription) error {
		_, err := svc.Projects.Subscriptions.Patch(name,
			&pubsubv1.UpdateSubscriptionRequest{Subscription: sub, UpdateMask: mask}).Do()

		return err
	}
	modifyPush := func(name string, cfg *pubsubv1.PushConfig) error {
		_, err := svc.Projects.Subscriptions.ModifyPushConfig(name, &pubsubv1.ModifyPushConfigRequest{PushConfig: cfg}).Do()

		return err
	}

	others := map[string]*pubsubv1.Subscription{
		"bigqueryConfig":     {BigqueryConfig: &pubsubv1.BigQueryConfig{Table: "p.d.t"}},
		"cloudStorageConfig": {CloudStorageConfig: &pubsubv1.CloudStorageConfig{Bucket: "my-bucket"}},
		"bigtableConfig":     {BigtableConfig: &pubsubv1.BigtableConfig{Table: "projects/p/instances/i/tables/t"}},
	}

	for field, other := range others {
		name := retSub + "-" + field
		mustSub(t, svc, name, &pubsubv1.Subscription{Topic: retTopic, PushConfig: push})

		requireStatus(t, patch(name, field, other), http.StatusBadRequest, "push + "+field)

		got, err := svc.Projects.Subscriptions.Get(name).Do()
		if err != nil || got.PushConfig == nil || got.BigqueryConfig != nil || got.CloudStorageConfig != nil || got.BigtableConfig != nil {
			t.Fatalf("after the rejected %s patch: %+v, %v; want only pushConfig", field, got, err)
		}

		if err = patch(name, "pushConfig,"+field, other); err != nil {
			t.Fatalf("switch from pushConfig to %s: %v", field, err)
		}

		requireStatus(t, modifyPush(name, push), http.StatusBadRequest, "modifyPushConfig with "+field)

		if err = modifyPush(name, &pubsubv1.PushConfig{}); err != nil {
			t.Fatalf("modifyPushConfig to an empty config with %s: %v", field, err)
		}

		if err = patch(name, field+",pushConfig", &pubsubv1.Subscription{PushConfig: push}); err != nil {
			t.Fatalf("switch from %s to pushConfig: %v", field, err)
		}
	}
}

func TestSDKPubSubTopicSnapshotsListKey(t *testing.T) {
	svc := newSDKService(t)
	ctx := context.Background()

	mustTopic(t, svc, "projects/demo/topics/tsnap")
	mustSub(t, svc, "projects/demo/subscriptions/tsnap-s", &pubsubv1.Subscription{Topic: "projects/demo/topics/tsnap"})

	if _, err := svc.Projects.Snapshots.Create("projects/demo/snapshots/tsnap-1", &pubsubv1.CreateSnapshotRequest{
		Subscription: "projects/demo/subscriptions/tsnap-s",
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("Snapshots.Create: %v", err)
	}

	resp, err := svc.Projects.Topics.Snapshots.List("projects/demo/topics/tsnap").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Topics.Snapshots.List: %v", err)
	}

	if len(resp.Snapshots) != 1 || resp.Snapshots[0] != "projects/demo/snapshots/tsnap-1" {
		t.Fatalf("snapshots = %v, want [projects/demo/snapshots/tsnap-1]", resp.Snapshots)
	}
}

func TestSDKPubSubSnapshotIAM(t *testing.T) {
	svc := newSDKService(t)
	ctx := context.Background()

	mustTopic(t, svc, "projects/demo/topics/siam")
	mustSub(t, svc, "projects/demo/subscriptions/siam-s", &pubsubv1.Subscription{Topic: "projects/demo/topics/siam"})

	const snap = "projects/demo/snapshots/siam-1"

	if _, err := svc.Projects.Snapshots.Create(snap, &pubsubv1.CreateSnapshotRequest{
		Subscription: "projects/demo/subscriptions/siam-s",
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("Snapshots.Create: %v", err)
	}

	if _, err := svc.Projects.Snapshots.SetIamPolicy(snap, &pubsubv1.SetIamPolicyRequest{
		Policy: &pubsubv1.Policy{Bindings: []*pubsubv1.Binding{{Role: "roles/pubsub.viewer", Members: []string{"user:a@b.com"}}}},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("Snapshots.SetIamPolicy: %v", err)
	}

	pol, err := svc.Projects.Snapshots.GetIamPolicy(snap).Context(ctx).Do()
	if err != nil || len(pol.Bindings) != 1 {
		t.Fatalf("Snapshots.GetIamPolicy: pol=%+v err=%v", pol, err)
	}

	perm, err := svc.Projects.Snapshots.TestIamPermissions(snap, &pubsubv1.TestIamPermissionsRequest{
		Permissions: []string{"pubsub.snapshots.get"},
	}).Context(ctx).Do()
	if err != nil || len(perm.Permissions) != 1 {
		t.Fatalf("Snapshots.TestIamPermissions: perm=%+v err=%v", perm, err)
	}
}

func TestSDKPubSubSchemas(t *testing.T) {
	svc := newSDKService(t)
	ctx := context.Background()

	const (
		parent = "projects/demo"
		avro   = `{"type":"record","name":"R","fields":[{"name":"a","type":"string"}]}`
		avro2  = `{"type":"record","name":"R","fields":[{"name":"b","type":"string"}]}`
	)

	_, err := svc.Projects.Schemas.Validate(parent, &pubsubv1.ValidateSchemaRequest{
		Schema: &pubsubv1.Schema{Type: "AVRO", Definition: "{not json"},
	}).Context(ctx).Do()
	requireStatus(t, err, http.StatusBadRequest, "validate bad avro")

	if _, err = svc.Projects.Schemas.Validate(parent, &pubsubv1.ValidateSchemaRequest{
		Schema: &pubsubv1.Schema{Type: "AVRO", Definition: avro},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("validate good avro: %v", err)
	}

	created, err := svc.Projects.Schemas.Create(parent, &pubsubv1.Schema{Type: "AVRO", Definition: avro}).
		SchemaId("orders").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Schemas.Create: %v", err)
	}

	if created.Name != "projects/demo/schemas/orders" || created.RevisionId == "" {
		t.Fatalf("created = %+v", created)
	}

	_, err = svc.Projects.Schemas.Create(parent, &pubsubv1.Schema{Type: "AVRO", Definition: avro}).SchemaId("orders").Context(ctx).Do()
	requireStatus(t, err, http.StatusConflict, "duplicate schema")

	got, err := svc.Projects.Schemas.Get(created.Name).Context(ctx).Do()
	if err != nil || got.Definition != avro {
		t.Fatalf("Schemas.Get: %+v err=%v", got, err)
	}

	committed, err := svc.Projects.Schemas.Commit(created.Name, &pubsubv1.CommitSchemaRequest{
		Schema: &pubsubv1.Schema{Type: "AVRO", Definition: avro2},
	}).Context(ctx).Do()
	if err != nil || committed.RevisionId == created.RevisionId {
		t.Fatalf("Schemas.Commit: %+v err=%v", committed, err)
	}

	revs, err := svc.Projects.Schemas.ListRevisions(created.Name).Context(ctx).Do()
	if err != nil || len(revs.Schemas) != 2 {
		t.Fatalf("ListRevisions: %+v err=%v", revs, err)
	}

	list, err := svc.Projects.Schemas.List(parent).Context(ctx).Do()
	if err != nil || len(list.Schemas) != 1 || !strings.HasSuffix(list.Schemas[0].Name, "/orders") {
		t.Fatalf("Schemas.List: %+v err=%v", list, err)
	}

	if _, err = svc.Projects.Schemas.Delete(created.Name).Context(ctx).Do(); err != nil {
		t.Fatalf("Schemas.Delete: %v", err)
	}

	_, err = svc.Projects.Schemas.Get(created.Name).Context(ctx).Do()
	requireStatus(t, err, http.StatusNotFound, "get deleted schema")
}
