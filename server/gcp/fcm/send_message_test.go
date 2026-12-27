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
