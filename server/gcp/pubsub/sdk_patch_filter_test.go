package pubsub_test

import (
	"context"
	"encoding/base64"
	"net/http"
	"strings"
	"testing"

	pubsubv1 "google.golang.org/api/pubsub/v1"
)

// TestSDKPubSubSubscriptionPatch guards subscriptions.patch: an in-place update
// of ackDeadlineSeconds via updateMask is reflected on a subsequent Get (real
// Terraform / SDK Update path; previously returned 405).
func TestSDKPubSubSubscriptionPatch(t *testing.T) {
	svc := newSDKService(t)
	ctx := context.Background()

	mustTopic(t, svc, "projects/demo/topics/pt-id")
	mustSub(t, svc, "projects/demo/subscriptions/ps-id",
		&pubsubv1.Subscription{Topic: "projects/demo/topics/pt-id", AckDeadlineSeconds: 10})

	_, err := svc.Projects.Subscriptions.Patch("projects/demo/subscriptions/ps-id",
		&pubsubv1.UpdateSubscriptionRequest{
			Subscription: &pubsubv1.Subscription{AckDeadlineSeconds: 30},
			UpdateMask:   "ackDeadlineSeconds",
		}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Subscriptions.Patch: %v", err)
	}

	got, err := svc.Projects.Subscriptions.Get("projects/demo/subscriptions/ps-id").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.AckDeadlineSeconds != 30 {
		t.Fatalf("ackDeadlineSeconds=%d, want 30", got.AckDeadlineSeconds)
	}
}

// TestSDKPubSubSubscriptionPatchMaskScope guards that only masked fields change:
// patching labels leaves ackDeadlineSeconds untouched.
func TestSDKPubSubSubscriptionPatchMaskScope(t *testing.T) {
	svc := newSDKService(t)
	ctx := context.Background()

	mustTopic(t, svc, "projects/demo/topics/pms")
	mustSub(t, svc, "projects/demo/subscriptions/pms",
		&pubsubv1.Subscription{Topic: "projects/demo/topics/pms", AckDeadlineSeconds: 25})

	if _, err := svc.Projects.Subscriptions.Patch("projects/demo/subscriptions/pms",
		&pubsubv1.UpdateSubscriptionRequest{
			Subscription: &pubsubv1.Subscription{Labels: map[string]string{"env": "prod"}, AckDeadlineSeconds: 99},
			UpdateMask:   "labels",
		}).Context(ctx).Do(); err != nil {
		t.Fatalf("Patch: %v", err)
	}

	got, err := svc.Projects.Subscriptions.Get("projects/demo/subscriptions/pms").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.AckDeadlineSeconds != 25 {
		t.Errorf("ackDeadlineSeconds=%d, want 25 (not in mask, must be unchanged)", got.AckDeadlineSeconds)
	}

	if got.Labels["env"] != "prod" {
		t.Errorf("labels[env]=%q, want prod", got.Labels["env"])
	}
}

// TestSDKPubSubSubscriptionPatchFilterImmutable guards that changing the
// immutable filter field is rejected.
func TestSDKPubSubSubscriptionPatchFilterImmutable(t *testing.T) {
	svc := newSDKService(t)
	ctx := context.Background()

	mustTopic(t, svc, "projects/demo/topics/pf-id")
	mustSub(t, svc, "projects/demo/subscriptions/pf-id",
		&pubsubv1.Subscription{Topic: "projects/demo/topics/pf-id", Filter: `attributes.a = "1"`})

	_, err := svc.Projects.Subscriptions.Patch("projects/demo/subscriptions/pf-id",
		&pubsubv1.UpdateSubscriptionRequest{
			Subscription: &pubsubv1.Subscription{Filter: `attributes.a = "2"`},
			UpdateMask:   "filter",
		}).Context(ctx).Do()
	if err == nil {
		t.Fatal("patching immutable filter returned nil error, want rejection")
	}
}

// TestSDKPubSubSubscriptionPatchFixedFields guards that message ordering and
// detached cannot be changed by a patch, in either direction or spelling, and
// that a rejected patch changes none of the other masked fields.
func TestSDKPubSubSubscriptionPatchFixedFields(t *testing.T) {
	svc := newSDKService(t)
	mustTopic(t, svc, retTopic)

	const ordered, detached = retSub + "-ordered", retSub + "-detached"

	mustSub(t, svc, retSub, &pubsubv1.Subscription{Topic: retTopic, AckDeadlineSeconds: 20})
	mustSub(t, svc, ordered, &pubsubv1.Subscription{Topic: retTopic, AckDeadlineSeconds: 20, EnableMessageOrdering: true})
	mustSub(t, svc, detached, &pubsubv1.Subscription{Topic: retTopic, AckDeadlineSeconds: 20})

	if _, err := svc.Projects.Subscriptions.Detach(detached).Do(); err != nil {
		t.Fatalf("detach: %v", err)
	}

	for _, c := range []struct {
		sub, mask, field string
		value            bool
	}{
		{retSub, "enableMessageOrdering", "enableMessageOrdering", true},
		{retSub, "enable_message_ordering", "enableMessageOrdering", true},
		{ordered, "enableMessageOrdering", "enableMessageOrdering", false},
		{retSub, "detached", "detached", true},
		{detached, "detached", "detached", false},
	} {
		_, err := svc.Projects.Subscriptions.Patch(c.sub, &pubsubv1.UpdateSubscriptionRequest{
			Subscription: &pubsubv1.Subscription{
				AckDeadlineSeconds: 30, EnableMessageOrdering: c.value, Detached: c.value,
			},
			UpdateMask: "ackDeadlineSeconds," + c.mask,
		}).Do()
		requireStatus(t, err, http.StatusBadRequest, c.sub+" mask "+c.mask)

		if !strings.Contains(err.Error(), c.field) {
			t.Errorf("mask %s: error %v does not name the field", c.mask, err)
		}
	}

	for name, want := range map[string][2]bool{retSub: {false, false}, ordered: {true, false}, detached: {false, true}} {
		got, err := svc.Projects.Subscriptions.Get(name).Do()
		if err != nil || got.EnableMessageOrdering != want[0] || got.Detached != want[1] || got.AckDeadlineSeconds != 20 {
			t.Errorf("%s = %+v, %v; want ordering %t, detached %t, ack deadline 20", name, got, err, want[0], want[1])
		}
	}
}

// TestSDKPubSubSubscriptionPatchUnchangedFixedFields guards that a mask may name
// a fixed field whose value stays the same (AIP-203), as a client that sends the
// whole resource does. The other masked fields still change.
func TestSDKPubSubSubscriptionPatchUnchangedFixedFields(t *testing.T) {
	svc := newSDKService(t)
	mustTopic(t, svc, retTopic)
	mustSub(t, svc, retSub, &pubsubv1.Subscription{
		Topic: retTopic, AckDeadlineSeconds: 20, EnableMessageOrdering: true, Filter: `attributes.a = "1"`,
	})

	sub, err := svc.Projects.Subscriptions.Get(retSub).Do()
	if err != nil {
		t.Fatalf("get: %v", err)
	}

	patch := func(mask string) error {
		_, err := svc.Projects.Subscriptions.Patch(retSub,
			&pubsubv1.UpdateSubscriptionRequest{Subscription: sub, UpdateMask: mask}).Do()

		return err
	}

	sub.AckDeadlineSeconds = 30
	if err := patch("ackDeadlineSeconds,enableMessageOrdering"); err != nil {
		t.Errorf("unchanged enableMessageOrdering: %v", err)
	}

	sub.AckDeadlineSeconds = 40
	if err := patch("name,topic,filter,detached,enable_message_ordering,ackDeadlineSeconds"); err != nil {
		t.Errorf("every fixed field unchanged: %v", err)
	}

	// The URL carries the name, so the body may leave it out.
	sub.Name, sub.AckDeadlineSeconds = "", 45
	if err := patch("name,ackDeadlineSeconds"); err != nil {
		t.Errorf("name only in the URL: %v", err)
	}

	sub.Name = retSub + "-other"
	requireRefusal(t, patch("name,ackDeadlineSeconds"), http.StatusBadRequest,
		`field "name" is immutable and cannot be updated`)

	sub.AckDeadlineSeconds, sub.EnableMessageOrdering = 50, false
	requireRefusal(t, patch("ackDeadlineSeconds,enableMessageOrdering"), http.StatusBadRequest,
		`field "enableMessageOrdering" is immutable and cannot be updated`)

	got, err := svc.Projects.Subscriptions.Get(retSub).Do()
	if err != nil || got.AckDeadlineSeconds != 45 || !got.EnableMessageOrdering {
		t.Errorf("subscription = %+v, %v; want ack deadline 45 with ordering", got, err)
	}
}

// TestSDKPubSubTopicPatch guards topics.patch: labels update is reflected on Get.
func TestSDKPubSubTopicPatch(t *testing.T) {
	svc := newSDKService(t)
	ctx := context.Background()

	mustTopic(t, svc, "projects/demo/topics/tp-id")

	if _, err := svc.Projects.Topics.Patch("projects/demo/topics/tp-id",
		&pubsubv1.UpdateTopicRequest{
			Topic:      &pubsubv1.Topic{Labels: map[string]string{"team": "core"}},
			UpdateMask: "labels",
		}).Context(ctx).Do(); err != nil {
		t.Fatalf("Topics.Patch: %v", err)
	}

	got, err := svc.Projects.Topics.Get("projects/demo/topics/tp-id").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.Labels["team"] != "core" {
		t.Fatalf("labels[team]=%q, want core", got.Labels["team"])
	}
}

// TestSDKPubSubFilterDelivery guards that a subscription filter is evaluated on
// delivery: only messages whose attributes match are pulled; non-matching ones
// are filtered out (auto-acked) and never delivered.
func TestSDKPubSubFilterDelivery(t *testing.T) {
	svc := newSDKService(t)

	mustTopic(t, svc, "projects/demo/topics/flt")
	mustSub(t, svc, "projects/demo/subscriptions/flt",
		&pubsubv1.Subscription{Topic: "projects/demo/topics/flt", Filter: `attributes.color = "red"`})

	publish(t, svc, "projects/demo/topics/flt",
		&pubsubv1.PubsubMessage{
			Data:       base64.StdEncoding.EncodeToString([]byte("r")),
			Attributes: map[string]string{"color": "red"},
		},
		&pubsubv1.PubsubMessage{
			Data:       base64.StdEncoding.EncodeToString([]byte("b")),
			Attributes: map[string]string{"color": "blue"},
		},
	)

	resp := pull(t, svc, "projects/demo/subscriptions/flt", 10)
	if len(resp.ReceivedMessages) != 1 {
		t.Fatalf("filtered pull got %d messages, want 1 (only red)", len(resp.ReceivedMessages))
	}

	if got := resp.ReceivedMessages[0].Message.Attributes["color"]; got != "red" {
		t.Fatalf("delivered color=%q, want red", got)
	}
}

// TestSDKPubSubFilterPrefixAndBoolean guards hasPrefix + AND/OR/NOT combinations.
func TestSDKPubSubFilterPrefixAndBoolean(t *testing.T) {
	svc := newSDKService(t)

	mustTopic(t, svc, "projects/demo/topics/fltp")
	mustSub(t, svc, "projects/demo/subscriptions/fltp", &pubsubv1.Subscription{
		Topic:  "projects/demo/topics/fltp",
		Filter: `hasPrefix(attributes.name, "co") AND NOT attributes:skip`,
	})

	publish(t, svc, "projects/demo/topics/fltp",
		&pubsubv1.PubsubMessage{ // matches: name starts with "co", no skip attr
			Data:       base64.StdEncoding.EncodeToString([]byte("1")),
			Attributes: map[string]string{"name": "com"},
		},
		&pubsubv1.PubsubMessage{ // rejected: has skip attribute
			Data:       base64.StdEncoding.EncodeToString([]byte("2")),
			Attributes: map[string]string{"name": "core", "skip": "yes"},
		},
		&pubsubv1.PubsubMessage{ // rejected: wrong prefix
			Data:       base64.StdEncoding.EncodeToString([]byte("3")),
			Attributes: map[string]string{"name": "net"},
		},
	)

	resp := pull(t, svc, "projects/demo/subscriptions/fltp", 10)
	if len(resp.ReceivedMessages) != 1 {
		t.Fatalf("boolean-filter pull got %d, want 1", len(resp.ReceivedMessages))
	}

	if got := resp.ReceivedMessages[0].Message.Attributes["name"]; got != "com" {
		t.Fatalf("delivered name=%q, want com", got)
	}
}

// Filter string literals decode control, hexadecimal, octal and Unicode escapes.
func TestSDKPubSubFilterEscapes(t *testing.T) {
	svc := newSDKService(t)
	mustTopic(t, svc, retTopic)

	tests := []struct{ name, literal, value string }{
		{"carriage-return", `a\rb`, "a\rb"},
		{"newline-tab", `a\n\tb`, "a\n\tb"},
		{"other-controls", `\a\b\f\v`, "\a\b\f\v"},
		{"quote-backslash", `\"\\`, `"\`},
		{"hex", `\x41\x7a1`, "Az1"},
		{"hex-latin", `\xe9`, "é"},
		{"octal", `\1011`, "A1"},
		{"unicode", `\u307F`, "み"},
		{"long-unicode", `\U0001F600`, "😀"},
	}

	for _, tc := range tests {
		sub := retSub + "-" + tc.name
		mustSub(t, svc, sub, &pubsubv1.Subscription{Topic: retTopic, Filter: `attributes.k = "` + tc.literal + `"`})
		publish(t, svc, retTopic,
			&pubsubv1.PubsubMessage{Attributes: map[string]string{"k": strings.ReplaceAll(tc.literal, `\`, "")}},
			&pubsubv1.PubsubMessage{Attributes: map[string]string{"k": tc.value}})

		got := pull(t, svc, sub, 10).ReceivedMessages
		if len(got) != 1 || got[0].Message.Attributes["k"] != tc.value {
			t.Errorf("%s: filter %s delivered %d messages, want only %q", tc.name, tc.literal, len(got), tc.value)
		}
	}

	for _, bad := range []string{`\x4`, `\xzz`, `\18`, `\u30`, `\U0001F60`, `\U00110000`} {
		_, err := svc.Projects.Subscriptions.Create(retSub,
			&pubsubv1.Subscription{Topic: retTopic, Filter: `attributes.k = "` + bad + `"`}).Do()
		requireStatus(t, err, http.StatusBadRequest, "filter escape "+bad)
	}
}

// requireRefusal checks that err has the status code and names msg.
func requireRefusal(t *testing.T, err error, code int, msg string) {
	t.Helper()

	requireStatus(t, err, code, msg)

	if err != nil && !strings.Contains(err.Error(), msg) {
		t.Errorf("error = %v, want it to say %q", err, msg)
	}
}
