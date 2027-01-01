package pubsub

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	statesnapshot "github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	gcppubsub "github.com/stackshy/cloudemu/v2/providers/gcp/pubsub"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// call sends a request to the handler and decodes the answer into out.
func call(t *testing.T, h *Handler, method, path string, in, out any) {
	t.Helper()

	body, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, "/v1/projects/demo/"+path, bytes.NewReader(body)))

	if rec.Code != http.StatusOK {
		t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body)
	}

	if out == nil {
		return
	}

	if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
		t.Fatal(err)
	}
}

func pullAll(t *testing.T, h *Handler) []receivedMessage {
	t.Helper()

	var got pullResponse
	call(t, h, http.MethodPost, "subscriptions/sss:pull", pullRequest{MaxMessages: 10}, &got)

	return got.ReceivedMessages
}

// Acked messages nobody can reach are pruned so logs and ack maps stay bounded,
// a snapshot keeps them, and the cursors survive persistence.
func TestPruneBoundsLogAndAckMaps(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(config.WithClock(clock), config.WithProjectID("demo"))
	src := gcppubsub.New(opts)
	h := New(src, "demo")

	call(t, h, http.MethodPut, "topics/ttt", topic{}, nil)
	call(t, h, http.MethodPut, "subscriptions/sss", subscription{Topic: "projects/demo/topics/ttt"}, nil)

	drain := func(n int) {
		for range n {
			src.PublishEvent(context.Background(), "demo", "ttt", &mqdriver.PubSubMessage{Data: "x"})

			for _, m := range pullAll(t, h) {
				call(t, h, http.MethodPost, "subscriptions/sss:acknowledge", acknowledgeRequest{AckIDs: []string{m.AckID}}, nil)
			}
		}
	}

	drain(50)

	if log := src.TopicLog("demo", "ttt"); len(log.Messages) != 0 || log.Base != 50 {
		t.Fatalf("log=%d base=%d", len(log.Messages), log.Base)
	}

	call(t, h, http.MethodPut, "snapshots/keep", createSnapshotRequest{Subscription: "projects/demo/subscriptions/sss"}, nil)
	drain(5)

	if log := src.TopicLog("demo", "ttt"); len(log.Messages) != 5 || log.Base != 50 {
		t.Fatalf("with a snapshot: log=%d base=%d", len(log.Messages), log.Base)
	}

	call(t, h, http.MethodDelete, "snapshots/keep", nil, nil)
	src.PublishEvent(context.Background(), "demo", "ttt", &mqdriver.PubSubMessage{Data: "kept"})

	cursor, err := src.SubscriptionCursor("demo", "sss")
	if err != nil || len(cursor.Acked) != 0 {
		t.Fatalf("cursor = %+v, %v", cursor, err)
	}

	data, err := snapshottest.Take(context.Background(), src, statesnapshot.Options{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	dst := gcppubsub.New(opts)
	restored := New(dst, "demo")

	if err := dst.Restore(context.Background(), data); err != nil {
		t.Fatalf("restore: %v", err)
	}

	got := pullAll(t, restored)
	if len(got) != 1 || got[0].Message.Data != encodeData("kept") || dst.TopicLog("demo", "ttt").Base != 55 {
		t.Fatalf("restored delivery = %+v", got)
	}
}
