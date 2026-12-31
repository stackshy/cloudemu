package eventarc

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// triggerNameParts counts projects/{p}/locations/{l}/triggers/{id}.
const triggerNameParts = 6

// CloudEvent attributes of an event carried on a Pub/Sub transport topic, in
// the CloudEvents Pub/Sub binding.
const (
	ceID      = "ce-id"
	ceSource  = "ce-source"
	ceType    = "ce-type"
	ceSubject = "ce-subject"
	ceTime    = "ce-time"
)

// TransportPublisher publishes an event to a trigger's transport topic. Pub/Sub
// implements it.
type TransportPublisher interface {
	PublishEvent(ctx context.Context, project, topic string, msg *mqdriver.PubSubMessage) mqdriver.PubSubMessage
}

// SetTransportPublisher wires Pub/Sub, which carries the events of Google
// sources to the triggers.
func (m *Mock) SetTransportPublisher(p TransportPublisher) { m.transport = p }

// transportMessage is the part of a PubsubMessage delivery reads.
type transportMessage struct {
	Data        string            `json:"data"`
	Attributes  map[string]string `json:"attributes"`
	MessageID   string            `json:"messageId"`
	PublishTime string            `json:"publishTime"`
}

// DeliverPubSub delivers a message received on a trigger's subscription,
// reporting whether the trigger's destination accepted it. message is the
// PubsubMessage JSON. A routed message is an event a Google source put on the
// transport, described by its ce-* attributes; any other message, whatever its
// attributes, is a messagePublished event.
//
//cloudemu:nointercept Pub/Sub delivers the messages of trigger subscriptions through it; no Eventarc operation
func (m *Mock) DeliverPubSub(ctx context.Context, trigger, topic, subscription string, message []byte, routed bool) bool {
	parts := strings.Split(trigger, "/")

	var msg transportMessage
	if len(parts) != triggerNameParts || json.Unmarshal(message, &msg) != nil {
		return true
	}

	var event *ebdriver.Event
	if routed {
		event = routedEvent(&msg)
	} else {
		event = publishedEvent(&msg, topic, subscription, message)
	}

	if event == nil {
		return true
	}

	return m.DeliverToTrigger(ctx, m.busFor(parts[1], parts[3]), parts[5], event)
}

// busFor is the backing bus of the triggers of a project's location.
func (m *Mock) busFor(project, location string) string {
	name, legacy := ebdriver.EventarcBusNames(project, location)
	if bd, ok := m.buses.Get(legacy); ok && bd.info.Scope.Project == project {
		return legacy
	}

	return name
}

// routedEvent rebuilds the CloudEvent a Google source put on the transport.
func routedEvent(msg *transportMessage) *ebdriver.Event {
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
		DetailType: ebdriver.EventarcPubsubPublished,
		Detail:     string(data),
		Time:       at,
	}
}

// InvokeForObjectEvent routes a Cloud Storage object change to the triggers
// filtering on it, through each trigger's transport topic, so delivery is
// asynchronous and retried like any trigger event.
//
//cloudemu:nointercept Cloud Storage delivers its events through it; no Eventarc operation
func (m *Mock) InvokeForObjectEvent(ctx context.Context, bucket, eventType string, resource []byte) {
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
		Time:       m.opts.Clock.Now().UTC(),
	}

	for _, ref := range m.MatchingTriggers(ctx, event) {
		m.routeEvent(ctx, ref, event)
	}
}

// routeEvent publishes event to the trigger's transport topic, or delivers it
// directly when the trigger has none.
func (m *Mock) routeEvent(ctx context.Context, ref ebdriver.EventarcTriggerRef, event *ebdriver.Event) {
	topic := m.transportTopic(ref)
	if m.transport == nil || topic == "" {
		m.DeliverToTrigger(ctx, ref.Bus, ref.Name, event)

		return
	}

	m.transport.PublishEvent(ctx, scope.FromPath(topic), lastSegment(topic), &mqdriver.PubSubMessage{
		Data: event.Detail,
		Attributes: map[string]string{
			ceID: event.ID, ceSource: event.Source, ceType: event.DetailType, ceSubject: event.Subject,
			ceTime: event.Time.Format(time.RFC3339Nano),
		},
		Routed: true,
	})
}

// transportTopic is the topic the server handler keeps with the trigger in the
// rule's description, or "" for a rule of the Go API.
func (m *Mock) transportTopic(ref ebdriver.EventarcTriggerRef) string {
	bd, ok := m.buses.Get(ref.Bus)
	if !ok {
		return ""
	}

	rd, ok := bd.rules.Get(ref.Name)
	if !ok {
		return ""
	}

	var meta struct {
		Topic string `json:"topic"`
	}

	if json.Unmarshal([]byte(rd.rule.Description), &meta) != nil {
		return ""
	}

	return meta.Topic
}
