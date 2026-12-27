package pubsub_test

import (
	"net/http"
	"strings"
	"testing"

	pubsubv1 "google.golang.org/api/pubsub/v1"

	"github.com/stackshy/cloudemu/v2"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// newPlainService serves a backend that exposes only the MessageQueue driver,
// as a wrapper around the provider does.
func newPlainService(t *testing.T) *pubsubv1.Service {
	t.Helper()

	svc, _ := serveScoped(t, struct{ mqdriver.MessageQueue }{cloudemu.NewGCP().PubSub})

	return svc
}

func requireRefusal(t *testing.T, err error, code int, msg string) {
	t.Helper()

	if !isStatus(err, code) || !strings.Contains(err.Error(), msg) {
		t.Errorf("got %v, want HTTP %d with %q", err, code, msg)
	}
}

// TestSDKPubSubPlainBackendTopics guards that topics work, with the same rules,
// on a backend without the Pub/Sub extras.
func TestSDKPubSubPlainBackendTopics(t *testing.T) {
	svc := newPlainService(t)
	topic := topicPath(projA, "orders")

	mustCreateTopic(t, svc, projA, "orders", map[string]string{"env": "dev"})

	_, err := svc.Projects.Topics.Create(topicPath(projA, "bad"),
		&pubsubv1.Topic{Labels: map[string]string{"Env": "dev"}}).Do()
	requireRefusal(t, err, http.StatusBadRequest, `invalid label key "Env"`)

	patch := func(mask string) error {
		_, err := svc.Projects.Topics.Patch(topic, &pubsubv1.UpdateTopicRequest{
			Topic: &pubsubv1.Topic{Labels: map[string]string{"env": "prod"}}, UpdateMask: mask,
		}).Do()

		return err
	}

	if err := patch("labels"); err != nil {
		t.Fatalf("patch: %v", err)
	}

	requireRefusal(t, patch("nope"), http.StatusBadRequest, "'nope' is not a known Topic field")

	got, err := svc.Projects.Topics.Get(topic).Do()
	if err != nil || got.Labels["env"] != "prod" {
		t.Errorf("topic = %+v, %v; want env=prod", got, err)
	}

	if _, err := svc.Projects.Topics.Publish(topic, &pubsubv1.PublishRequest{
		Messages: []*pubsubv1.PubsubMessage{{Data: "aGk="}},
	}).Do(); err != nil {
		t.Errorf("publish: %v", err)
	}
}

// TestSDKPubSubPlainBackendPull guards pull and seek to a time on a backend
// without the Pub/Sub extras: a subscription that does not exist is NOT_FOUND
// even when a topic has its name.
func TestSDKPubSubPlainBackendPull(t *testing.T) {
	svc := newPlainService(t)
	subs := svc.Projects.Subscriptions
	sub := subPath(projA, "worker")
	pull := &pubsubv1.PullRequest{MaxMessages: 1}

	mustCreateTopic(t, svc, projA, "orders", nil)
	mustCreateSub(t, svc, projA, "worker", topicPath(projA, "orders"))

	if _, err := svc.Projects.Topics.Publish(topicPath(projA, "orders"), &pubsubv1.PublishRequest{
		Messages: []*pubsubv1.PubsubMessage{{Data: "aGk="}},
	}).Do(); err != nil {
		t.Fatalf("publish: %v", err)
	}

	got, err := subs.Pull(sub, pull).Do()
	if err != nil || len(got.ReceivedMessages) != 1 || got.ReceivedMessages[0].Message.Data != "aGk=" {
		t.Fatalf("pull = %+v, %v; want the published message", got, err)
	}

	_, err = subs.Pull(subPath(projA, "orders"), pull).Do()
	requireRefusal(t, err, http.StatusNotFound, "subscription orders not found")

	// Seeking back to before the publish makes the message available again.
	if _, err := subs.Seek(sub, &pubsubv1.SeekRequest{Time: "2020-01-01T00:00:00Z"}).Do(); err != nil {
		t.Fatalf("seek to a time: %v", err)
	}

	if got, err = subs.Pull(sub, pull).Do(); err != nil || len(got.ReceivedMessages) != 1 {
		t.Errorf("pull after seek = %+v, %v; want one message", got, err)
	}

	_, err = subs.Seek(sub, &pubsubv1.SeekRequest{Time: "yesterday"}).Do()
	requireRefusal(t, err, http.StatusBadRequest, "invalid time")

	if _, err := subs.Detach(sub).Do(); err != nil {
		t.Fatalf("detach: %v", err)
	}

	_, err = subs.Pull(sub, pull).Do()
	requireRefusal(t, err, http.StatusBadRequest, "subscription worker is detached")
}

// TestSDKPubSubPlainBackendDeliveryConfig guards creates, patches and
// modifyPushConfig on a backend without the Pub/Sub extras: valid ones work and
// a second delivery config is refused.
func TestSDKPubSubPlainBackendDeliveryConfig(t *testing.T) {
	const conflict = "Only one of push_config"

	svc := newPlainService(t)
	subs := svc.Projects.Subscriptions
	topic := topicPath(projA, "orders")
	push := &pubsubv1.PushConfig{PushEndpoint: "https://example.com/a"}
	bq := &pubsubv1.BigQueryConfig{Table: "p.d.t"}

	mustCreateTopic(t, svc, projA, "orders", nil)
	mustCreateSub(t, svc, projA, "pull", topic)

	if _, err := subs.Create(subPath(projA, "warehouse"), &pubsubv1.Subscription{Topic: topic, BigqueryConfig: bq}).Do(); err != nil {
		t.Fatalf("create with one delivery config: %v", err)
	}

	_, err := subs.Create(subPath(projA, "both"),
		&pubsubv1.Subscription{Topic: topic, PushConfig: push, BigqueryConfig: bq}).Do()
	requireRefusal(t, err, http.StatusBadRequest, conflict)

	if _, err := subs.ModifyPushConfig(subPath(projA, "pull"),
		&pubsubv1.ModifyPushConfigRequest{PushConfig: push}).Do(); err != nil {
		t.Fatalf("modifyPushConfig: %v", err)
	}

	_, err = subs.ModifyPushConfig(subPath(projA, "warehouse"), &pubsubv1.ModifyPushConfigRequest{PushConfig: push}).Do()
	requireRefusal(t, err, http.StatusBadRequest, conflict)

	patch := func(mask string) error {
		_, err := subs.Patch(subPath(projA, "pull"), &pubsubv1.UpdateSubscriptionRequest{
			Subscription: &pubsubv1.Subscription{AckDeadlineSeconds: 30, BigqueryConfig: bq}, UpdateMask: mask,
		}).Do()

		return err
	}

	if err := patch("ackDeadlineSeconds"); err != nil {
		t.Errorf("patch ackDeadlineSeconds: %v", err)
	}

	requireRefusal(t, patch("bigqueryConfig"), http.StatusBadRequest, conflict)

	got, err := subs.Get(subPath(projA, "pull")).Do()
	if err != nil || got.AckDeadlineSeconds != 30 || got.PushConfig == nil || got.BigqueryConfig != nil {
		t.Errorf("subscription = %+v, %v; want ack deadline 30 and only pushConfig", got, err)
	}
}
