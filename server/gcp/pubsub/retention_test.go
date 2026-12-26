package pubsub

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	statesnapshot "github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	gcppubsub "github.com/stackshy/cloudemu/v2/providers/gcp/pubsub"
)

// Acked messages nobody can reach are pruned so logs and ack maps stay bounded,
// and the cursors survive persistence.
func TestPruneBoundsLogAndAckMaps(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	src := gcppubsub.New(config.NewOptions(config.WithClock(clock)))
	h := New(src, "demo")
	topicKey, subKey := h.keyFor("demo", "ttt"), h.keyFor("demo", "sss")

	h.newSub(subKey, topicKey, &subscription{Name: subscriptionName("demo", "sss")}, nil)

	for i := range 50 {
		h.PublishMessage(context.Background(), "demo", "ttt", fmt.Append(nil, i), nil)

		h.mu.Lock()
		sub := h.subs[subKey]
		for _, m := range h.deliver(sub, 10) {
			sub.acked[sub.outstanding[m.AckID].msgIdx] = true
			delete(sub.outstanding, m.AckID)
		}
		h.mu.Unlock()
	}

	h.mu.Lock()
	h.pruneLocked(topicKey)
	ts, sub := h.topicLog(topicKey), h.subs[subKey]
	h.mu.Unlock()

	if len(ts.Messages) != 0 || ts.Base != 50 || len(sub.acked) != 0 || len(sub.deliveryAttempts) != 0 {
		t.Fatalf("log=%d base=%d acked=%d attempts=%d", len(ts.Messages), ts.Base, len(sub.acked), len(sub.deliveryAttempts))
	}

	h.PublishMessage(context.Background(), "demo", "ttt", []byte("kept"), nil)

	data, err := snapshottest.Take(context.Background(), src, statesnapshot.Options{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	dst := gcppubsub.New(config.NewOptions(config.WithClock(clock)))
	restored := New(dst, "demo")

	if err := dst.Restore(context.Background(), data); err != nil {
		t.Fatalf("restore: %v", err)
	}

	restored.mu.Lock()
	defer restored.mu.Unlock()

	got := restored.deliver(restored.subs[subKey], 10)
	if len(got) != 1 || got[0].Message.Data != encodeData("kept") || restored.topicLog(topicKey).Base != 50 {
		t.Fatalf("restored delivery = %+v", got)
	}

	if restored.subs[subKey].start != 0 || restored.subs[subKey].end != nil {
		t.Fatalf("restored cursors changed")
	}
}
