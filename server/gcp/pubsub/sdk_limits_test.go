package pubsub_test

import (
	"encoding/base64"
	"net/http"
	"strconv"
	"strings"
	"testing"

	pubsubv1 "google.golang.org/api/pubsub/v1"
)

func TestSDKPubSubTopicLimits(t *testing.T) {
	svc := newSDKService(t)

	tooMany := map[string]string{}
	for i := range 65 {
		tooMany["k"+strings.Repeat("a", i%60)+string(rune('a'+i%26))] = "v"
	}

	tests := []struct {
		name  string
		topic *pubsubv1.Topic
		want  int
	}{
		{"upper label key", &pubsubv1.Topic{Labels: map[string]string{"Env": "x"}}, http.StatusBadRequest},
		{"digit label key", &pubsubv1.Topic{Labels: map[string]string{"1a": "x"}}, http.StatusBadRequest},
		{"long label value", &pubsubv1.Topic{Labels: map[string]string{"a": strings.Repeat("v", 64)}}, http.StatusBadRequest},
		{"too many labels", &pubsubv1.Topic{Labels: tooMany}, http.StatusBadRequest},
		{"short retention", &pubsubv1.Topic{MessageRetentionDuration: "599s"}, http.StatusBadRequest},
		{"long retention", &pubsubv1.Topic{MessageRetentionDuration: "2678401s"}, http.StatusBadRequest},
		{"missing schema", &pubsubv1.Topic{
			SchemaSettings: &pubsubv1.SchemaSettings{Schema: "projects/demo/schemas/nope"},
		}, http.StatusNotFound},
	}

	for _, tc := range tests {
		_, err := svc.Projects.Topics.Create(retTopic, tc.topic).Do()
		requireStatus(t, err, tc.want, tc.name)
	}
}

func TestSDKPubSubSubscriptionLimits(t *testing.T) {
	svc := newSDKService(t)
	mustTopic(t, svc, retTopic)

	dl := func(topic string, n int64) *pubsubv1.DeadLetterPolicy {
		return &pubsubv1.DeadLetterPolicy{DeadLetterTopic: topic, MaxDeliveryAttempts: n}
	}

	tests := []struct {
		name string
		sub  *pubsubv1.Subscription
		want int
	}{
		{"retention", &pubsubv1.Subscription{MessageRetentionDuration: "60s"}, http.StatusBadRequest},
		{"filter length", &pubsubv1.Subscription{Filter: `attributes.a = "` + strings.Repeat("x", 256) + `"`}, http.StatusBadRequest},
		{"ttl under a day", &pubsubv1.Subscription{
			MessageRetentionDuration: "600s", ExpirationPolicy: &pubsubv1.ExpirationPolicy{Ttl: "3600s"},
		}, http.StatusBadRequest},
		{"ttl under retention", &pubsubv1.Subscription{
			ExpirationPolicy: &pubsubv1.ExpirationPolicy{Ttl: "86400s"},
		}, http.StatusBadRequest},
		{"backoff", &pubsubv1.Subscription{RetryPolicy: &pubsubv1.RetryPolicy{MaximumBackoff: "601s"}}, http.StatusBadRequest},
		{"backoff order", &pubsubv1.Subscription{
			RetryPolicy: &pubsubv1.RetryPolicy{MinimumBackoff: "30s", MaximumBackoff: "20s"},
		}, http.StatusBadRequest},
		{"attempts low", &pubsubv1.Subscription{DeadLetterPolicy: dl(retTopic, 4)}, http.StatusBadRequest},
		{"attempts high", &pubsubv1.Subscription{DeadLetterPolicy: dl(retTopic, 101)}, http.StatusBadRequest},
		{"attempts low without topic", &pubsubv1.Subscription{DeadLetterPolicy: dl("", 2)}, http.StatusBadRequest},
		{"attempts high without topic", &pubsubv1.Subscription{DeadLetterPolicy: dl("", 101)}, http.StatusBadRequest},
		{"missing dead letter topic", &pubsubv1.Subscription{DeadLetterPolicy: dl(retTopic+"-nope", 5)}, http.StatusNotFound},
	}

	for _, tc := range tests {
		tc.sub.Topic = retTopic
		_, err := svc.Projects.Subscriptions.Create(retSub, tc.sub).Do()
		requireStatus(t, err, tc.want, tc.name)
	}

	mustSub(t, svc, retSub+"-attempts", &pubsubv1.Subscription{Topic: retTopic, DeadLetterPolicy: dl("", 5)})
	mustSub(t, svc, retSub, &pubsubv1.Subscription{Topic: retTopic})

	_, err := svc.Projects.Subscriptions.Patch(retSub, &pubsubv1.UpdateSubscriptionRequest{
		Subscription: &pubsubv1.Subscription{MessageRetentionDuration: "1s"}, UpdateMask: "messageRetentionDuration",
	}).Do()
	requireStatus(t, err, http.StatusBadRequest, "patch retention")

	got, err := svc.Projects.Subscriptions.Get(retSub).Do()
	if err != nil || got.MessageRetentionDuration != "604800s" {
		t.Fatalf("rejected patch changed the subscription: %+v, %v", got, err)
	}
}

func TestSDKPubSubMessageLimits(t *testing.T) {
	svc := newSDKService(t)
	mustTopic(t, svc, retTopic)

	data := func(n int) string { return base64.StdEncoding.EncodeToString(make([]byte, n)) }
	manyAttrs := map[string]string{}

	for i := range 101 {
		manyAttrs[strings.Repeat("a", i+1)] = "v"
	}

	bad := map[string]*pubsubv1.PubsubMessage{
		"attribute count": {Attributes: manyAttrs},
		"attribute key":   {Attributes: map[string]string{strings.Repeat("k", 257): "v"}},
		"goog key":        {Attributes: map[string]string{"googx": "v"}},
		"attribute value": {Attributes: map[string]string{"k": strings.Repeat("v", 1025)}},
		"ordering key":    {Data: "eA==", OrderingKey: strings.Repeat("k", 1025)},
		"too large":       {Data: data(10<<20 + 1)},
	}

	for name, msg := range bad {
		_, err := svc.Projects.Topics.Publish(retTopic,
			&pubsubv1.PublishRequest{Messages: []*pubsubv1.PubsubMessage{msg}}).Do()
		requireStatus(t, err, http.StatusBadRequest, name)
	}

	publish(t, svc, retTopic, &pubsubv1.PubsubMessage{Data: data(10 << 20)})
}

func TestSDKPubSubAvroSchemaPublish(t *testing.T) {
	const def = `{"type":"record","name":"Order","fields":[{"name":"id","type":"string"},{"name":"qty","type":"int"}]}`

	tests := []struct {
		encoding  string
		good, bad string
	}{
		{"JSON", `{"id":"a","qty":2}`, `{"id":"a","qty":"2"}`},
		{"BINARY", "\x02a\x04", "\x02a"},
	}

	for _, tc := range tests {
		svc := newSDKService(t)

		if _, err := svc.Projects.Schemas.Create("projects/demo",
			&pubsubv1.Schema{Type: "AVRO", Definition: def}).SchemaId("order").Do(); err != nil {
			t.Fatalf("create schema: %v", err)
		}

		if _, err := svc.Projects.Topics.Create(retTopic, &pubsubv1.Topic{SchemaSettings: &pubsubv1.SchemaSettings{
			Schema: "projects/demo/schemas/order", Encoding: tc.encoding,
		}}).Do(); err != nil {
			t.Fatalf("create topic: %v", err)
		}

		publish(t, svc, retTopic, text(tc.good))

		_, err := svc.Projects.Topics.Publish(retTopic,
			&pubsubv1.PublishRequest{Messages: []*pubsubv1.PubsubMessage{text(tc.bad)}}).Do()
		requireStatus(t, err, http.StatusBadRequest, tc.encoding+" non-conforming")

		if _, err := svc.Projects.Schemas.Delete("projects/demo/schemas/order").Do(); err != nil {
			t.Fatalf("delete schema: %v", err)
		}

		got, err := svc.Projects.Topics.Get(retTopic).Do()
		if err != nil || got.SchemaSettings.Schema != "_deleted-schema_" {
			t.Fatalf("topic after schema delete = %+v, %v", got, err)
		}

		_, err = svc.Projects.Topics.Publish(retTopic,
			&pubsubv1.PublishRequest{Messages: []*pubsubv1.PubsubMessage{text(tc.good)}}).Do()
		requireStatus(t, err, http.StatusBadRequest, "publish with deleted schema")
	}
}

// TestValidatePublishLimits publishes at and over the limits of one request.
func TestValidatePublishLimits(t *testing.T) {
	const (
		maxMessages = 1000
		maxBytes    = 10 << 20
	)

	svc := newSDKService(t)
	mustTopic(t, svc, retTopic)

	many := make([]*pubsubv1.PubsubMessage, maxMessages+1)
	for i := range many {
		many[i] = &pubsubv1.PubsubMessage{Data: "aGk="}
	}

	big := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("a", maxBytes+1)))

	for _, tc := range []struct {
		name string
		msgs []*pubsubv1.PubsubMessage
		want int
	}{
		{"one message", many[:1], http.StatusOK},
		{"max count", many[:maxMessages], http.StatusOK},
		{"over count", many, http.StatusBadRequest},
		{"over bytes", []*pubsubv1.PubsubMessage{{Data: big}}, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := svc.Projects.Topics.Publish(retTopic, &pubsubv1.PublishRequest{Messages: tc.msgs}).Do()
			if tc.want != http.StatusOK {
				requireStatus(t, err, tc.want, tc.name)
				return
			}

			if err != nil || len(out.MessageIds) != len(tc.msgs) {
				t.Fatalf("publish of %d messages: %+v, %v", len(tc.msgs), out, err)
			}
		})
	}
}

// TestSDKPubSubExpirationTTL guards that expirationPolicy.ttl must be a
// protobuf duration of at least one day, on create and on patch.
func TestSDKPubSubExpirationTTL(t *testing.T) {
	svc := newSDKService(t)
	mustTopic(t, svc, retTopic)
	mustSub(t, svc, retSub, &pubsubv1.Subscription{Topic: retTopic})

	bad := []string{
		"abc", "abcs", "s", "-5s", "-86400s", "nans", "infs", "1e6s", "0x15180s", "86400", "86400 s",
		"86399.9s", "86399.999999999s", "86400.1234567891s", "315576000001s",
	}
	for _, ttl := range bad {
		policy := &pubsubv1.ExpirationPolicy{Ttl: ttl}
		_, err := svc.Projects.Subscriptions.Create(retSub+"-bad", &pubsubv1.Subscription{
			Topic: retTopic, MessageRetentionDuration: "600s", ExpirationPolicy: policy,
		}).Do()
		requireStatus(t, err, http.StatusBadRequest, "create ttl "+ttl)

		if !strings.Contains(err.Error(), "expirationPolicy.ttl") || !strings.Contains(err.Error(), `"`+ttl+`"`) {
			t.Errorf("ttl %q: error %v does not name the field and value", ttl, err)
		}

		_, err = svc.Projects.Subscriptions.Patch(retSub, &pubsubv1.UpdateSubscriptionRequest{
			Subscription: &pubsubv1.Subscription{ExpirationPolicy: policy},
			UpdateMask:   "expirationPolicy",
		}).Do()
		requireStatus(t, err, http.StatusBadRequest, "patch ttl "+ttl)
	}

	// Durations exceeding time.Duration must still round-trip unchanged.
	for i, ttl := range []string{
		"86400s", "+86400s", "86400.5s", "31536000s", "315360000s",
		"10000000000s", "315576000000s", "315576000000.500s",
	} {
		name := retSub + "-good" + strconv.Itoa(i)
		mustSub(t, svc, name, &pubsubv1.Subscription{
			Topic: retTopic, MessageRetentionDuration: "600s", ExpirationPolicy: &pubsubv1.ExpirationPolicy{Ttl: ttl},
		})

		got, err := svc.Projects.Subscriptions.Get(name).Do()
		if err != nil || got.ExpirationPolicy == nil || got.ExpirationPolicy.Ttl != ttl {
			t.Errorf("ttl %q did not round-trip: %+v, %v", ttl, got, err)
		}
	}
}

func TestSDKPubSubOmittedTTLAndFractionalBackoff(t *testing.T) {
	svc := newSDKService(t)
	mustTopic(t, svc, retTopic)
	mustSub(t, svc, retSub, &pubsubv1.Subscription{
		Topic: retTopic, ExpirationPolicy: &pubsubv1.ExpirationPolicy{},
		RetryPolicy: &pubsubv1.RetryPolicy{MinimumBackoff: ".5s"},
	})
}
