package fcm_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	notifdriver "github.com/stackshy/cloudemu/v2/services/notification/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// newFCMServer returns the URL of a server with FCM and its backing driver.
func newFCMServer(t *testing.T) (string, notifdriver.Notification) {
	t.Helper()

	cloud := cloudemu.NewGCP()
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{FCM: cloud.FCM}))
	t.Cleanup(ts.Close)

	return ts.URL, cloud.FCM
}

// postSend posts a raw messages:send body, for JSON the generated client
// cannot produce, and returns the HTTP status and the response body.
func postSend(t *testing.T, baseURL, body string) (int, string) {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost,
		baseURL+"/v1/projects/"+testProject+"/messages:send", strings.NewReader(body))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST messages:send: %v", err)
	}
	defer resp.Body.Close()

	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}

	return resp.StatusCode, string(out)
}

// TestSendValidateOnlyFieldNames: a dry run publishes nothing under both JSON
// names of the field. The Firebase Admin SDKs send validate_only.
func TestSendValidateOnlyFieldNames(t *testing.T) {
	for _, field := range []string{"validate_only", "validateOnly"} {
		t.Run(field, func(t *testing.T) {
			url, drv := newFCMServer(t)

			code, body := postSend(t, url, `{"`+field+`":true,"message":{"topic":"dry"}}`)
			if code != http.StatusOK || !strings.Contains(body, "/messages/fake_message_id") {
				t.Fatalf("dry run: got %d %s, want 200 with fake_message_id", code, body)
			}

			code, body = postSend(t, url, `{"`+field+`":true,"message":{"fid":"f1","data":{"ok":"v"}}}`)
			if code != http.StatusOK || !strings.Contains(body, "/messages/fake_message_id") {
				t.Fatalf("FID dry run: got %d %s, want 200 with fake_message_id", code, body)
			}

			wantInvalid(t, url, `{"`+field+`":true,"message":{"condition":"bad"}}`, "message.condition")
			wantInvalid(t, url, `{"`+field+`":true,"message":{"topic":"dry","data":{"from":"billing"}}}`, "message.data")
			wantInvalid(t, url, `{"`+field+`":true,"message":{"topic":"dry","android":{"data":{"from":"billing"}}}}`, "message.android.data")

			topics, err := drv.ListTopics(context.Background(), scope.Scope{})
			if err != nil {
				t.Fatalf("ListTopics: %v", err)
			}

			if len(topics) != 0 {
				t.Fatalf("dry run created topics: %v", topics)
			}

			code, body = postSend(t, url, `{"`+field+`":false,"message":{"topic":"dry"}}`)
			if code != http.StatusOK || strings.Contains(body, "fake_message_id") {
				t.Fatalf("real send: got %d %s, want 200 with a real message id", code, body)
			}
		})
	}
}

// wantInvalid posts body and checks the 400 INVALID_ARGUMENT answer names want.
func wantInvalid(t *testing.T, url, body, want string) {
	t.Helper()

	code, out := postSend(t, url, body)
	if code != http.StatusBadRequest || !strings.Contains(out, `"status":"INVALID_ARGUMENT"`) || !strings.Contains(out, want) {
		t.Errorf("%.120s: got %d %s, want 400 INVALID_ARGUMENT naming %q", body, code, out, want)
	}
}

// wantSent posts body and checks it is accepted.
func wantSent(t *testing.T, url, body string) {
	t.Helper()

	if code, out := postSend(t, url, body); code != http.StatusOK || !strings.Contains(out, "/messages/") {
		t.Errorf("%.120s: got %d %s, want 200 with a message name", body, code, out)
	}
}

// TestSendTargets: fid is a target of its own, and exactly one target is set.
func TestSendTargets(t *testing.T) {
	url, _ := newFCMServer(t)

	for _, target := range []string{`"fid":"f1"`, `"token":"t1"`, `"topic":"news"`, `"condition":"'a' in topics"`} {
		wantSent(t, url, `{"message":{`+target+`}}`)
	}

	wantInvalid(t, url, `{}`, "message is required")
	wantInvalid(t, url, `{"message":{"fid":"f1","topic":"news"}}`, "got fid, topic")
	wantInvalid(t, url, `{"message":{"fid":"f1","token":"t1"}}`, "got fid, token")
	wantInvalid(t, url, `{"validate_only":true,"message":{"fid":"f1","topic":"news"}}`, "got fid, topic")
	wantInvalid(t, url, `{"message":{"notification":{"title":"t"}}}`, "fid, token, topic, condition is required")
}

// TestSendTopicName: a topic name matches [a-zA-Z0-9-_.~%]{1,900}.
func TestSendTopicName(t *testing.T) {
	url, _ := newFCMServer(t)

	wantSent(t, url, `{"message":{"topic":"aZ09-_.~%"}}`)
	wantSent(t, url, `{"message":{"topic":"`+strings.Repeat("a", 900)+`"}}`)

	for _, name := range []string{"bad topic!", "a/b", "/topics/news", "caf\u00e9", `news\n`, strings.Repeat("a", 901)} {
		wantInvalid(t, url, `{"message":{"topic":"`+name+`"}}`, "message.topic")
		wantInvalid(t, url, `{"validateOnly":true,"message":{"topic":"`+name+`"}}`, "message.topic")
	}
}

// TestSendCondition: a condition is a boolean expression over at most five
// topics.
func TestSendCondition(t *testing.T) {
	url, _ := newFCMServer(t)

	for _, cond := range []string{
		"'TopicA' in topics",
		"'TopicA' in topics && ('TopicB' in topics || 'TopicC' in topics)",
		"'a' in topics||'b' in topics||'c' in topics||'d' in topics||'e' in topics",
		"(('a' in topics))",
		"!('a' in topics)",
	} {
		wantSent(t, url, `{"message":{"condition":"`+cond+`"}}`)
	}

	for _, cond := range []string{
		"garbage (((",
		"'a' in topics && ('b' in topics",
		"'a' in topics)",
		"'a' in topics &&",
		"'a' in topics 'b' in topics",
		"()",
		" ",
		"'a in topics",
		"'a' in topicsx",
		"'bad topic!' in topics",
		"'a' in topics || 'b' in topics || 'c' in topics || 'd' in topics || 'e' in topics || 'f' in topics",
	} {
		wantInvalid(t, url, `{"message":{"condition":"`+cond+`"}}`, "message.condition")
	}
}

// TestSendReservedDataKeys: data keys FCM uses itself are refused, in the
// common payload and in the Android one that overrides it.
func TestSendReservedDataKeys(t *testing.T) {
	url, _ := newFCMServer(t)

	for _, key := range []string{"from", "gcm", "message_type", "google.x", "gcm.notification.x"} {
		wantInvalid(t, url, `{"message":{"topic":"a","data":{"`+key+`":"v"}}}`, `message.data`)
		wantInvalid(t, url, `{"message":{"topic":"a","android":{"data":{"`+key+`":"v"}}}}`, `message.android.data`)
	}

	// Use the HTTP v1 reference's gcm.notification. prefix for both payloads.
	wantSent(t, url, `{"message":{"topic":"a","data":{"gcm.notificationx":"v"},"android":{"data":{"gcm.notificationx":"v"}}}}`)
	wantSent(t, url, `{"message":{"topic":"a","data":{"From":"v","from_user":"v","collapse_key":"v","googler":"v"}}}`)
	wantSent(t, url, `{"message":{"topic":"a","android":{"data":{"severity":"high"}}}}`)
}
