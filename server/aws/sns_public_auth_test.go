package aws

import (
	"net/http"
	"strings"
	"testing"
)

// TestSNSSubscriberLinksArePublicUnderEnforceAuth proves the two GET links an
// http(s) subscriber receives work without credentials under --enforce-auth,
// while every other SNS request still needs them.
func TestSNSSubscriberLinksArePublicUnderEnforceAuth(t *testing.T) {
	ts, _ := enforcedServer(t)

	code, body := doRaw(t, ts, rawReq{method: http.MethodGet, path: "/SimpleNotificationService-cloudemu.pem"})
	if code != http.StatusOK || !strings.Contains(body, "BEGIN CERTIFICATE") {
		t.Fatalf("signing cert: %d %s", code, body)
	}

	// A bad token is rejected by SNS itself (400), not by the auth gate (403).
	code, body = doRaw(t, ts, rawReq{
		method: http.MethodGet,
		path:   "/?Action=ConfirmSubscription&TopicArn=arn:aws:sns:us-east-1:000000000000:nope&Token=x",
	})
	if code == http.StatusForbidden || strings.Contains(body, missingTok) {
		t.Fatalf("SubscribeURL was gated by auth: %d %s", code, body)
	}

	for _, action := range []string{"ListTopics", "CreateTopic&Name=x", "Subscribe", "ConfirmSubscription"} {
		code, body = doRaw(t, ts, rawReq{
			method: http.MethodPost, path: "/", body: "Action=" + action,
			header: map[string]string{"Content-Type": formCT},
		})
		if code != http.StatusForbidden || !strings.Contains(body, missingTok) {
			t.Fatalf("unsigned POST %s should need auth: %d %s", action, code, body)
		}
	}

	// Only ConfirmSubscription via GET is public; other GET actions are not.
	code, _ = doRaw(t, ts, rawReq{method: http.MethodGet, path: "/?Action=ListTopics"})
	if code != http.StatusForbidden && code != http.StatusNotFound {
		t.Fatalf("GET ListTopics must not be public: %d", code)
	}
}
