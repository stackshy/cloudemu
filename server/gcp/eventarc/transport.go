package eventarc

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

// eventTypePubsubPublished is the event type of a trigger fed by a Pub/Sub topic.
const eventTypePubsubPublished = "google.cloud.pubsub.topic.v1.messagePublished"

// Transport manages the Pub/Sub resources Eventarc creates for triggers and
// channels. The pubsub handler implements it. Names are full resource names.
type Transport interface {
	TopicExists(ctx context.Context, topic string) bool
	CreateManagedTopic(ctx context.Context, topic string) error
	// CreateManagedSubscription subscribes a trigger to topic. Messages on it
	// are delivered to DeliverPubSub under the trigger's name.
	CreateManagedSubscription(ctx context.Context, subscription, topic, trigger string) error
	DeleteManagedTopic(ctx context.Context, topic string)
	DeleteManagedSubscription(ctx context.Context, subscription string)
}

// SetTransport wires the Pub/Sub handler. Without it a trigger still names a
// transport topic, which is not created.
func (h *Handler) SetTransport(t Transport) { h.transport = t }

// delivery is the part of the eventbus provider that routes one event.
type delivery interface {
	DeliverToTrigger(ctx context.Context, bus, trigger string, event *ebdriver.Event)
	DeliverDirectEvent(ctx context.Context, event *ebdriver.Event)
}

// DeliverPubSub delivers a message received on a trigger's subscription.
// message is the PubsubMessage JSON.
func (h *Handler) DeliverPubSub(ctx context.Context, trigger, topic, subscription string, message []byte) {
	d, ok := h.bus.(delivery)
	// projects/{p}/locations/{l}/triggers/{id}
	parts := strings.Split(trigger, "/")

	if !ok || len(parts) != triggerNameParts {
		return
	}

	var meta struct {
		MessageID   string `json:"messageId"`
		PublishTime string `json:"publishTime"`
	}

	if err := json.Unmarshal(message, &meta); err != nil {
		return
	}

	data, err := json.Marshal(map[string]any{"message": json.RawMessage(message), "subscription": subscription})
	if err != nil {
		return
	}

	at, _ := time.Parse(time.RFC3339Nano, meta.PublishTime)

	d.DeliverToTrigger(ctx, h.busFor(ctx, parts[1], parts[3]), parts[5], &ebdriver.Event{
		ID:         meta.MessageID,
		Source:     "//pubsub.googleapis.com/" + topic,
		DetailType: eventTypePubsubPublished,
		Detail:     string(data),
		Time:       at,
	})
}

// InvokeForObjectEvent delivers a Cloud Storage object change to the triggers
// filtering on it. It implements the gcs handler's FunctionInvoker.
func (h *Handler) InvokeForObjectEvent(ctx context.Context, bucket, eventType string, resource []byte) {
	d, ok := h.bus.(delivery)
	if !ok {
		return
	}

	var obj struct {
		Name       string `json:"name"`
		Generation string `json:"generation"`
	}

	if err := json.Unmarshal(resource, &obj); err != nil {
		return
	}

	d.DeliverDirectEvent(ctx, &ebdriver.Event{
		ID:         bucket + "/" + obj.Name + "/" + obj.Generation,
		Source:     "//storage.googleapis.com/projects/_/buckets/" + bucket,
		DetailType: eventType,
		Subject:    "objects/" + obj.Name,
		Detail:     string(resource),
	})
}
