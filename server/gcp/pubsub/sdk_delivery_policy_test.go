package pubsub_test

import (
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/api/googleapi"
	pubsubv1 "google.golang.org/api/pubsub/v1"
)

func nackAll(t *testing.T, svc *pubsubv1.Service, sub string, ids []string) {
	t.Helper()

	if _, err := svc.Projects.Subscriptions.ModifyAckDeadline(sub, &pubsubv1.ModifyAckDeadlineRequest{
		AckIds: ids, AckDeadlineSeconds: 0, ForceSendFields: []string{"AckDeadlineSeconds"},
	}).Do(); err != nil {
		t.Fatalf("nack: %v", err)
	}
}

// Redelivery waits for the exponential backoff of the retry policy.
func TestSDKPubSubRetryBackoff(t *testing.T) {
	svc, clock := newClockedService(t)

	mustTopic(t, svc, retTopic)
	mustSub(t, svc, retSub, &pubsubv1.Subscription{
		Topic: retTopic, RetryPolicy: &pubsubv1.RetryPolicy{MinimumBackoff: "20s", MaximumBackoff: "30s"},
	})
	publish(t, svc, retTopic, text("m"))

	ids := wantData(t, svc, retSub, "m")

	for _, wait := range []time.Duration{20 * time.Second, 30 * time.Second, 30 * time.Second} {
		nackAll(t, svc, retSub, ids)
		clock.Advance(wait - time.Second)
		wantData(t, svc, retSub, "")
		clock.Advance(time.Second)
		ids = wantData(t, svc, retSub, "m")
	}

	// A lapsed ack deadline backs off from the deadline.
	clock.Advance(11 * time.Second)
	wantData(t, svc, retSub, "")
	clock.Advance(30 * time.Second)
	wantData(t, svc, retSub, "m")
}

func TestSDKPubSubDeadLetterAttributes(t *testing.T) {
	svc := newSDKService(t)
	dlq, dlqSub := retTopic+"-dlq", retSub+"-dlq"

	mustTopic(t, svc, retTopic)
	mustTopic(t, svc, dlq)
	mustSub(t, svc, dlqSub, &pubsubv1.Subscription{Topic: dlq})
	mustSub(t, svc, retSub, &pubsubv1.Subscription{
		Topic: retTopic, DeadLetterPolicy: &pubsubv1.DeadLetterPolicy{DeadLetterTopic: dlq},
	})
	publish(t, svc, retTopic, text("poison"))

	for range 5 {
		nackAll(t, svc, retSub, wantData(t, svc, retSub, "poison"))
	}

	wantData(t, svc, retSub, "")

	got := pull(t, svc, dlqSub, 10).ReceivedMessages
	if len(got) != 1 {
		t.Fatalf("dead letter messages = %d, want 1", len(got))
	}

	attrs := got[0].Message.Attributes
	if attrs["CloudPubSubDeadLetterSourceDeliveryCount"] != "5" ||
		attrs["CloudPubSubDeadLetterSourceSubscription"] != "ret-sub" ||
		attrs["CloudPubSubDeadLetterSourceSubscriptionProject"] != "demo" ||
		attrs["CloudPubSubDeadLetterSourceTopicPublishTime"] == "" {
		t.Fatalf("attributes = %v", attrs)
	}
}

// Exactly-once subscriptions reject stale ack ids with per-id ErrorInfo.
// https://cloud.google.com/pubsub/docs/exactly-once-delivery
func TestSDKPubSubExactlyOnceStaleAck(t *testing.T) {
	svc, clock := newClockedService(t)

	mustTopic(t, svc, retTopic)
	mustSub(t, svc, retSub, &pubsubv1.Subscription{Topic: retTopic, EnableExactlyOnceDelivery: true})
	publish(t, svc, retTopic, text("m"))

	ids := wantData(t, svc, retSub, "m")
	clock.Advance(11 * time.Second)

	_, err := svc.Projects.Subscriptions.Acknowledge(retSub, &pubsubv1.AcknowledgeRequest{AckIds: ids}).Do()
	requireStatus(t, err, http.StatusBadRequest, "ack after deadline")

	var ge *googleapi.Error
	if !errors.As(err, &ge) || !strings.Contains(ge.Body, "PERMANENT_FAILURE_INVALID_ACK_ID") {
		t.Fatalf("error body = %v", err)
	}

	ack(t, svc, retSub, wantData(t, svc, retSub, "m"))
}

func TestSDKPubSubAckValidation(t *testing.T) {
	svc := newSDKService(t)

	mustTopic(t, svc, retTopic)
	mustSub(t, svc, retSub, &pubsubv1.Subscription{Topic: retTopic})

	_, err := svc.Projects.Subscriptions.Acknowledge(retSub, &pubsubv1.AcknowledgeRequest{}).Do()
	requireStatus(t, err, http.StatusBadRequest, "ack without ids")

	for _, secs := range []int64{-1, 601} {
		_, err = svc.Projects.Subscriptions.ModifyAckDeadline(retSub,
			&pubsubv1.ModifyAckDeadlineRequest{AckIds: []string{"x"}, AckDeadlineSeconds: secs}).Do()
		requireStatus(t, err, http.StatusBadRequest, "modifyAckDeadline out of range")
	}

	// Without exactly-once an unknown ack id is ignored.
	ack(t, svc, retSub, []string{"unknown"})
}

func TestSDKPubSubConcurrentAckPull(t *testing.T) {
	svc := newSDKService(t)

	mustTopic(t, svc, retTopic)
	mustSub(t, svc, retSub, &pubsubv1.Subscription{Topic: retTopic})

	var wg sync.WaitGroup

	for range 4 {
		wg.Add(1)

		go func() {
			defer wg.Done()

			for range 25 {
				_, _ = svc.Projects.Topics.Publish(retTopic,
					&pubsubv1.PublishRequest{Messages: []*pubsubv1.PubsubMessage{text("m")}}).Do()

				res, err := svc.Projects.Subscriptions.Pull(retSub, &pubsubv1.PullRequest{MaxMessages: 5}).Do()
				if err != nil {
					t.Error(err)
					return
				}

				for _, m := range res.ReceivedMessages {
					req := &pubsubv1.ModifyAckDeadlineRequest{AckIds: []string{m.AckId}, AckDeadlineSeconds: 30}
					_, _ = svc.Projects.Subscriptions.ModifyAckDeadline(retSub, req).Do()
					_, _ = svc.Projects.Subscriptions.Acknowledge(retSub,
						&pubsubv1.AcknowledgeRequest{AckIds: req.AckIds}).Do()
				}
			}
		}()
	}

	wg.Wait()
}
