package eventarc

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	eaprov "github.com/stackshy/cloudemu/v2/providers/gcp/eventarc"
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
	// PublishEvent publishes an event a Google source raised to a trigger's
	// transport topic.
	PublishEvent(ctx context.Context, topic string, data []byte, attributes map[string]string)
}

// SetTransport wires the Pub/Sub handler. Without it a trigger still names a
// transport topic, which is not created.
func (h *Handler) SetTransport(t Transport) { h.transport = t }

// delivery is the part of the eventbus provider that routes events.
type delivery interface {
	DeliverToTrigger(ctx context.Context, bus, trigger string, event *ebdriver.Event) bool
	MatchingTriggers(ctx context.Context, event *ebdriver.Event) []eaprov.TriggerRef
}

// CloudEvent attributes of an event carried on a Pub/Sub transport topic, in
// the CloudEvents Pub/Sub binding.
const (
	ceID      = "ce-id"
	ceSource  = "ce-source"
	ceType    = "ce-type"
	ceSubject = "ce-subject"
	ceTime    = "ce-time"
)

// transportMessage is the part of a PubsubMessage delivery reads.
type transportMessage struct {
	Data        string            `json:"data"`
	Attributes  map[string]string `json:"attributes"`
	MessageID   string            `json:"messageId"`
	PublishTime string            `json:"publishTime"`
}

// DeliverPubSub delivers a message received on a trigger's subscription,
// reporting whether the trigger's destination accepted it. message is the
// PubsubMessage JSON. A message carrying ce-* attributes is an event a Google
// source routed through the transport; any other message is a
// messagePublished event.
func (h *Handler) DeliverPubSub(ctx context.Context, trigger, topic, subscription string, message []byte) bool {
	d, ok := h.bus.(delivery)
	// projects/{p}/locations/{l}/triggers/{id}
	parts := strings.Split(trigger, "/")

	var msg transportMessage
	if !ok || len(parts) != triggerNameParts || json.Unmarshal(message, &msg) != nil {
		return true
	}

	event := routedEvent(&msg)
	if event == nil {
		event = publishedEvent(&msg, topic, subscription, message)
	}

	if event == nil {
		return true
	}

	return d.DeliverToTrigger(ctx, h.busFor(ctx, parts[1], parts[3]), parts[5], event)
}

// routedEvent rebuilds the CloudEvent a Google source put on the transport, or
// returns nil when the message is not one.
func routedEvent(msg *transportMessage) *ebdriver.Event {
	if msg.Attributes[ceType] == "" {
		return nil
	}

	data, err := base64.StdEncoding.DecodeString(msg.Data)
	if err != nil {
		return nil
	}

	at, _ := time.Parse(time.RFC3339Nano, msg.Attributes[ceTime])

	return &ebdriver.Event{
		ID:         msg.Attributes[ceID],
		Source:     msg.Attributes[ceSource],
		DetailType: msg.Attributes[ceType],
		Subject:    msg.Attributes[ceSubject],
		Detail:     string(data),
		Time:       at,
	}
}

func publishedEvent(msg *transportMessage, topic, subscription string, raw []byte) *ebdriver.Event {
	data, err := json.Marshal(map[string]any{"message": json.RawMessage(raw), "subscription": subscription})
	if err != nil {
		return nil
	}

	at, _ := time.Parse(time.RFC3339Nano, msg.PublishTime)

	return &ebdriver.Event{
		ID:         msg.MessageID,
		Source:     "//pubsub.googleapis.com/" + topic,
		DetailType: eventTypePubsubPublished,
		Detail:     string(data),
		Time:       at,
	}
}

// InvokeForObjectEvent routes a Cloud Storage object change to the triggers
// filtering on it, through each trigger's transport topic, so delivery is
// asynchronous and retried like any trigger event. It implements the gcs
// handler's FunctionInvoker.
func (h *Handler) InvokeForObjectEvent(ctx context.Context, bucket, eventType string, resource []byte) {
	d, ok := h.bus.(delivery)
	if !ok {
		return
	}

	var obj struct {
		Name string `json:"name"`
	}

	if err := json.Unmarshal(resource, &obj); err != nil {
		return
	}

	event := &ebdriver.Event{
		// Every event gets its own id, so a consumer deduplicating on ce-id
		// keeps finalized, metadataUpdated and deleted of one object apart.
		ID:         idgen.UUID(),
		Source:     "//storage.googleapis.com/projects/_/buckets/" + bucket,
		DetailType: eventType,
		Subject:    "objects/" + obj.Name,
		Detail:     string(resource),
		Time:       h.clock.Now().UTC(),
	}

	for _, ref := range d.MatchingTriggers(ctx, event) {
		h.routeEvent(ctx, d, ref, event)
	}
}

// routeEvent publishes event to the trigger's transport topic, or delivers it
// directly when no transport is wired.
func (h *Handler) routeEvent(ctx context.Context, d delivery, ref eaprov.TriggerRef, event *ebdriver.Event) {
	rule, err := h.bus.GetRule(ctx, ref.Bus, ref.Name)
	if err != nil {
		return
	}

	meta := decodeTriggerMeta(rule.Description)
	if h.transport == nil || meta.Topic == "" {
		d.DeliverToTrigger(ctx, ref.Bus, ref.Name, event)
		return
	}

	h.transport.PublishEvent(ctx, meta.Topic, []byte(event.Detail), map[string]string{
		ceID: event.ID, ceSource: event.Source, ceType: event.DetailType, ceSubject: event.Subject,
		ceTime: event.Time.Format(time.RFC3339Nano),
	})
}
