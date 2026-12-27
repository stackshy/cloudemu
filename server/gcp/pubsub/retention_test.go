package pubsub

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	gcppubsub "github.com/stackshy/cloudemu/v2/providers/gcp/pubsub"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// Acked messages nobody can reach are pruned so logs and ack maps stay bounded,
// and the cursors survive persistence.
func TestPruneBoundsLogAndAckMaps(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	h := New(gcppubsub.New(config.NewOptions(config.WithClock(clock))), "demo")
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
	ts, sub := h.topics[topicKey], h.subs[subKey]
	h.mu.Unlock()

	if len(ts.messages) != 0 || ts.base != 50 || len(sub.acked) != 0 || len(sub.deliveryAttempts) != 0 {
		t.Fatalf("log=%d base=%d acked=%d attempts=%d", len(ts.messages), ts.base, len(sub.acked), len(sub.deliveryAttempts))
	}

	h.PublishMessage(context.Background(), "demo", "ttt", []byte("kept"), nil)

	data, err := h.ExportWire()
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	restored := New(gcppubsub.New(config.NewOptions(config.WithClock(clock))), "demo")
	if err := restored.ImportWire(data); err != nil {
		t.Fatalf("import: %v", err)
	}

	restored.mu.Lock()
	defer restored.mu.Unlock()

	got := restored.deliver(restored.subs[subKey], 10)
	if len(got) != 1 || got[0].Message.Data != encodeData("kept") || restored.topics[topicKey].base != 50 {
		t.Fatalf("restored delivery = %+v", got)
	}

	if restored.subs[subKey].start != 0 || restored.subs[subKey].end != nil {
		t.Fatalf("restored cursors changed")
	}
}

// A backend without the Pub/Sub extras holds no snapshots, so its topic logs
// are pruned too.
func TestPrunePlainBackend(t *testing.T) {
	plain := struct{ mqdriver.MessageQueue }{gcppubsub.New(config.NewOptions())}
	h := New(plain, "demo")

	for i := range 50 {
		h.PublishMessage(context.Background(), "demo", "ttt", fmt.Append(nil, i), nil)
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	if ts := h.topics[h.keyFor("demo", "ttt")]; len(ts.messages) != 0 || ts.base != 50 {
		t.Fatalf("log=%d base=%d, want 0 and 50", len(ts.messages), ts.base)
	}
}
