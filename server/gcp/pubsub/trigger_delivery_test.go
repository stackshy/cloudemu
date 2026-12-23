package pubsub_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/recursionguard"
	pubsubsrv "github.com/stackshy/cloudemu/v2/server/gcp/pubsub"
)

// fakeTrigger rejects every message and records the attempts.
type fakeTrigger struct {
	mu     sync.Mutex
	depths []int
}

func (f *fakeTrigger) DeliverPubSub(ctx context.Context, _, _, _ string, _ []byte) bool {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.depths = append(f.depths, recursionguard.Depth(ctx))

	return false
}

func (f *fakeTrigger) attempts() []int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]int(nil), f.depths...)
}

func waitAttempts(t *testing.T, f *fakeTrigger, n int) {
	t.Helper()

	deadline := time.Now().Add(5 * time.Second)
	for len(f.attempts()) < n {
		if time.Now().After(deadline) {
			t.Fatalf("attempts = %d, want %d", len(f.attempts()), n)
		}

		time.Sleep(10 * time.Millisecond)
	}
}

// TestTriggerSubscriptionRetriesThenDeadLetters: a trigger subscription keeps
// a rejected message, retries it on Tick after its backoff, forwards it to the
// dead letter topic once the attempts are spent, and carries the publisher's
// delivery depth to the trigger.
func TestTriggerSubscriptionRetriesThenDeadLetters(t *testing.T) {
	ctx := context.Background()
	h := pubsubsrv.New(cloudemu.NewGCP().PubSub, project)
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	fake := &fakeTrigger{}
	h.SetTriggerDeliverer(fake)

	topic := "projects/" + project + "/topics/trig"
	sub := "projects/" + project + "/subscriptions/trig-sub"

	if err := h.CreateManagedTopic(ctx, topic); err != nil {
		t.Fatal(err)
	}

	if err := h.CreateManagedSubscription(ctx, sub, topic, "projects/p/locations/l/triggers/t"); err != nil {
		t.Fatal(err)
	}

	doRequest(t, srv, http.MethodPut, topicURL("dlq"), `{}`)
	doRequest(t, srv, http.MethodPut, subURL("dlq-pull"), `{"topic":"projects/`+project+`/topics/dlq"}`)

	patch := doRequest(t, srv, http.MethodPatch, subURL("trig-sub"),
		`{"subscription":{"deadLetterPolicy":{"deadLetterTopic":"projects/`+project+`/topics/dlq","maxDeliveryAttempts":5}},`+
			`"updateMask":"deadLetterPolicy"}`)
	if patch.StatusCode != http.StatusOK {
		t.Fatalf("patch = %d: %s", patch.StatusCode, readBody(t, patch))
	}

	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+topicURL("trig")+":publish",
		strings.NewReader(`{"messages":[{"data":"aGk="}]}`))
	req.Header.Set(recursionguard.DepthHeader, "3")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	waitAttempts(t, fake, 1)

	if d := fake.attempts()[0]; d != 3 {
		t.Fatalf("delivery depth = %d, want 3", d)
	}

	for n := 2; n <= 5; n++ {
		h.Tick(time.Now().Add(time.Duration(n) * time.Hour))
		waitAttempts(t, fake, n)
	}

	pull := doRequest(t, srv, http.MethodPost, subURL("dlq-pull")+":pull", `{"maxMessages":10}`)

	var pr struct {
		ReceivedMessages []struct {
			Message struct {
				Attributes map[string]string `json:"attributes"`
			} `json:"message"`
		} `json:"receivedMessages"`
	}

	if err := json.Unmarshal([]byte(readBody(t, pull)), &pr); err != nil || len(pr.ReceivedMessages) != 1 {
		t.Fatalf("dead letter pull = %+v, %v", pr, err)
	}

	if got := pr.ReceivedMessages[0].Message.Attributes["CloudPubSubDeadLetterSourceDeliveryCount"]; got != "5" {
		t.Fatalf("delivery count = %q, want 5", got)
	}

	h.Tick(time.Now().Add(100 * time.Hour))
	time.Sleep(50 * time.Millisecond)

	if n := len(fake.attempts()); n != 5 {
		t.Fatalf("attempts after dead lettering = %d, want 5", n)
	}

	h.DeleteManagedSubscription(ctx, sub)
	h.DeleteManagedTopic(ctx, topic)

	if h.TopicExists(ctx, topic) {
		t.Fatal("managed topic still exists")
	}
}
