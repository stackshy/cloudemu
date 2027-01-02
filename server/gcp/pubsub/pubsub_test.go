package pubsub_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

const project = "demo"

func topicURL(name string) string {
	return "/v1/projects/" + project + "/topics/" + name
}

func subURL(name string) string {
	return "/v1/projects/" + project + "/subscriptions/" + name
}

func newServer(t *testing.T) *httptest.Server {
	t.Helper()

	cloud := cloudemu.NewGCP(config.WithGCPProjects(project))
	srv := httptest.NewServer(gcpserver.New(gcpserver.Drivers{
		PubSub:    cloud.PubSub,
		Firestore: cloud.Firestore, // exercise registration ordering
	}))
	t.Cleanup(srv.Close)

	return srv
}

func TestMatchesAcceptsTopicsAndSubscriptions(t *testing.T) {
	srv := newServer(t)

	for _, p := range []string{
		"/v1/projects/demo/topics",
		"/v1/projects/demo/subscriptions",
	} {
		resp, err := http.Get(srv.URL + p)
		if err != nil {
			t.Fatalf("GET %s: %v", p, err)
		}

		_ = resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s = %d, want 200", p, resp.StatusCode)
		}
	}
}

func TestMatchesRejectsFirestorePath(t *testing.T) {
	srv := newServer(t)

	resp, err := http.Post(
		srv.URL+"/v1/projects/demo/databases/(default)/documents:commit",
		"application/json", strings.NewReader(`{"writes":[]}`))
	if err != nil {
		t.Fatalf("firestore POST: %v", err)
	}

	defer resp.Body.Close()

	// Firestore handler should claim it (200), not pubsub.
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("firestore commit = %d, want 200 (firestore handler should win)", resp.StatusCode)
	}
}

func TestTopicLifecycle(t *testing.T) {
	srv := newServer(t)

	put := doRequest(t, srv, http.MethodPut, topicURL("orders"), `{}`)
	if put.StatusCode != http.StatusOK {
		t.Fatalf("PUT topic = %d, body: %s", put.StatusCode, readBody(t, put))
	}

	get := doRequest(t, srv, http.MethodGet, topicURL("orders"), "")

	var topicGot struct {
		Name string `json:"name"`
	}

	if err := json.NewDecoder(get.Body).Decode(&topicGot); err != nil {
		t.Fatalf("decode: %v", err)
	}

	_ = get.Body.Close()

	if !strings.HasSuffix(topicGot.Name, "/topics/orders") {
		t.Fatalf("name = %q, want suffix /topics/orders", topicGot.Name)
	}

	del := doRequest(t, srv, http.MethodDelete, topicURL("orders"), "")
	if del.StatusCode != http.StatusOK {
		t.Fatalf("DELETE topic = %d", del.StatusCode)
	}

	missing := doRequest(t, srv, http.MethodGet, topicURL("orders"), "")
	if missing.StatusCode != http.StatusNotFound {
		t.Fatalf("post-delete GET = %d, want 404", missing.StatusCode)
	}
}

func TestSubscriptionLifecycle(t *testing.T) {
	srv := newServer(t)

	if r := doRequest(t, srv, http.MethodPut, topicURL("events"), `{}`); r.StatusCode != http.StatusOK {
		t.Fatalf("create topic: %d", r.StatusCode)
	}

	body := `{"topic":"projects/demo/topics/events","ackDeadlineSeconds":30}`
	put := doRequest(t, srv, http.MethodPut, subURL("events"), body)
	if put.StatusCode != http.StatusOK {
		t.Fatalf("PUT subscription = %d, body: %s", put.StatusCode, readBody(t, put))
	}

	get := doRequest(t, srv, http.MethodGet, subURL("events"), "")
	if get.StatusCode != http.StatusOK {
		t.Fatalf("GET subscription = %d", get.StatusCode)
	}
}

func TestPublishAndPull(t *testing.T) {
	srv := newServer(t)

	if r := doRequest(t, srv, http.MethodPut, topicURL("loop"), `{}`); r.StatusCode != http.StatusOK {
		t.Fatalf("create topic: %d", r.StatusCode)
	}

	sub := doRequest(t, srv, http.MethodPut, subURL("loop"), `{"topic":"projects/`+project+`/topics/loop"}`)
	if sub.StatusCode != http.StatusOK {
		t.Fatalf("create subscription: %d", sub.StatusCode)
	}

	pubBody := `{"messages":[{"data":"` +
		base64.StdEncoding.EncodeToString([]byte("hello")) + `"}]}`

	pub := doRequest(t, srv, http.MethodPost, topicURL("loop")+":publish", pubBody)
	if pub.StatusCode != http.StatusOK {
		t.Fatalf("publish = %d", pub.StatusCode)
	}

	pull := doRequest(t, srv, http.MethodPost, subURL("loop")+":pull", `{"maxMessages":1}`)
	if pull.StatusCode != http.StatusOK {
		t.Fatalf("pull = %d", pull.StatusCode)
	}

	var pullResp struct {
		ReceivedMessages []struct {
			AckID   string `json:"ackId"`
			Message struct {
				MessageID string `json:"messageId"`
				Data      string `json:"data"`
			} `json:"message"`
		} `json:"receivedMessages"`
	}

	if err := json.NewDecoder(pull.Body).Decode(&pullResp); err != nil {
		t.Fatalf("decode pull: %v", err)
	}

	_ = pull.Body.Close()

	if len(pullResp.ReceivedMessages) != 1 {
		t.Fatalf("got %d messages, want 1", len(pullResp.ReceivedMessages))
	}

	got, _ := base64.StdEncoding.DecodeString(pullResp.ReceivedMessages[0].Message.Data)
	if string(got) != "hello" {
		t.Fatalf("body = %q, want hello", got)
	}

	ackBody := `{"ackIds":["` + pullResp.ReceivedMessages[0].AckID + `"]}`
	ack := doRequest(t, srv, http.MethodPost, subURL("loop")+":acknowledge", ackBody)
	if ack.StatusCode != http.StatusOK {
		t.Fatalf("ack = %d", ack.StatusCode)
	}
}

func TestPullEmpty(t *testing.T) {
	srv := newServer(t)

	if r := doRequest(t, srv, http.MethodPut, topicURL("empty"), `{}`); r.StatusCode != http.StatusOK {
		t.Fatalf("create topic: %d", r.StatusCode)
	}

	sub := doRequest(t, srv, http.MethodPut, subURL("empty"), `{"topic":"projects/`+project+`/topics/empty"}`)
	if sub.StatusCode != http.StatusOK {
		t.Fatalf("create subscription: %d", sub.StatusCode)
	}

	resp := doRequest(t, srv, http.MethodPost, subURL("empty")+":pull", `{"maxMessages":1}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pull = %d, want 200", resp.StatusCode)
	}

	body := readBody(t, resp)
	if strings.TrimSpace(body) != "{}" {
		t.Fatalf("empty pull = %s, want {}", body)
	}
}

// TestPullMissingSubscription guards that a pull never creates a subscription,
// not even when a topic has the same name.
func TestPullMissingSubscription(t *testing.T) {
	srv := newServer(t)

	if r := doRequest(t, srv, http.MethodPut, topicURL("ghost"), `{}`); r.StatusCode != http.StatusOK {
		t.Fatalf("create topic: %d", r.StatusCode)
	}

	for _, name := range []string{"ghost", "no-topic-either"} {
		pull := doRequest(t, srv, http.MethodPost, subURL(name)+":pull", `{"maxMessages":1}`)
		body := readBody(t, pull)

		if pull.StatusCode != http.StatusNotFound || !strings.Contains(body, `"NOT_FOUND"`) || !strings.Contains(body, name) {
			t.Errorf("pull %s = %d %s, want 404 NOT_FOUND naming it", name, pull.StatusCode, body)
		}

		if get := doRequest(t, srv, http.MethodGet, subURL(name), ""); get.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s after the pull = %d %s, want 404", name, get.StatusCode, readBody(t, get))
		}
	}
}

func TestPublishToMissingTopic(t *testing.T) {
	srv := newServer(t)

	pub := doRequest(t, srv, http.MethodPost, topicURL("nope")+":publish",
		`{"messages":[{"data":"eA=="}]}`)
	if pub.StatusCode != http.StatusNotFound {
		t.Fatalf("publish missing = %d, want 404", pub.StatusCode)
	}
}

func TestListTopics(t *testing.T) {
	srv := newServer(t)

	for _, n := range []string{"aaa", "bbb"} {
		_ = doRequest(t, srv, http.MethodPut, topicURL(n), `{}`)
	}

	resp := doRequest(t, srv, http.MethodGet, "/v1/projects/"+project+"/topics", "")

	var got struct {
		Topics []map[string]any `json:"topics"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatalf("decode: %v", err)
	}

	_ = resp.Body.Close()

	if len(got.Topics) != 2 {
		t.Fatalf("listed %d topics, want 2", len(got.Topics))
	}
}

// TestIamVerbMethods guards the HTTP method of each IAM verb: getIamPolicy is a
// GET, setIamPolicy and testIamPermissions are POSTs.
func TestIamVerbMethods(t *testing.T) {
	srv := newServer(t)

	doRequest(t, srv, http.MethodPut, topicURL("iam-verbs"), `{}`)
	doRequest(t, srv, http.MethodPut, subURL("iam-verbs"), `{"topic":"projects/`+project+`/topics/iam-verbs"}`)
	doRequest(t, srv, http.MethodPut, "/v1/projects/"+project+"/snapshots/iam-verbs",
		`{"subscription":"projects/`+project+`/subscriptions/iam-verbs"}`)
	doRequest(t, srv, http.MethodPost, "/v1/projects/"+project+"/schemas?schemaId=iam-verbs",
		`{"type":"AVRO","definition":"{\"type\":\"string\"}"}`)

	for _, res := range []string{"topics", "subscriptions", "snapshots", "schemas"} {
		for _, tc := range []struct {
			method, verb, body string
			want               int
		}{
			{http.MethodGet, "getIamPolicy", "", http.StatusOK},
			{http.MethodPost, "getIamPolicy", `{}`, http.StatusMethodNotAllowed},
			{http.MethodPost, "setIamPolicy", `{"policy":{}}`, http.StatusOK},
			{http.MethodPut, "setIamPolicy", `{"policy":{}}`, http.StatusMethodNotAllowed},
			{http.MethodPost, "testIamPermissions", `{"permissions":["pubsub.topics.get"]}`, http.StatusOK},
			{http.MethodPut, "testIamPermissions", `{"permissions":["pubsub.topics.get"]}`, http.StatusMethodNotAllowed},
		} {
			resp := doRequest(t, srv, tc.method, "/v1/projects/"+project+"/"+res+"/iam-verbs:"+tc.verb, tc.body)
			if body := readBody(t, resp); resp.StatusCode != tc.want {
				t.Errorf("%s %s:%s = %d, want %d: %s", tc.method, res, tc.verb, resp.StatusCode, tc.want, body)
			}
		}
	}
}

// helpers --------------------------------------------------------------------

func doRequest(t *testing.T, srv *httptest.Server, method, path, body string) *http.Response {
	t.Helper()

	var rdr io.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	}

	req, _ := http.NewRequestWithContext(context.Background(), method, srv.URL+path, rdr)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}

	return resp
}

func readBody(t *testing.T, resp *http.Response) string {
	t.Helper()

	defer resp.Body.Close()

	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}

	return strings.TrimSpace(string(b))
}
