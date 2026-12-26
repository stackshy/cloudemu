package pubsub

import (
	"context"
	"time"

	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// FunctionInvoker delivers a published message to every Cloud Function whose
// eventTrigger targets the topic. The Cloud Functions handler implements it. A
// slow or failing function never fails the publish.
type FunctionInvoker = interface {
	InvokeForTopic(ctx context.Context, project, topic string, event []byte)
}

// SetFunctionInvoker wires the Cloud Functions backend so a publish invokes any
// function whose eventTrigger targets the topic. Nil (the default) leaves
// function delivery a no-op.
func (h *Handler) SetFunctionInvoker(fi FunctionInvoker) { h.ps.SetFunctionInvoker(fi) }

// buildPubsubMessage renders a stored message as the wire message of a pull
// response.
func buildPubsubMessage(msg *mqdriver.PubSubMessage) pubsubMessage {
	return pubsubMessage{
		MessageID:   msg.ID,
		Data:        encodeData(msg.Data),
		Attributes:  msg.Attributes,
		OrderingKey: msg.OrderingKey,
		PublishTime: msg.PublishTime.Format(time.RFC3339Nano),
	}
}

// PublishToTopic is PublishMessage for producers that do not need the id,
// notably GCS object-change notifications. A nil data payload is delivered as
// an empty body.
func (h *Handler) PublishToTopic(ctx context.Context, project, topicShort string, data []byte, attributes map[string]string) {
	h.PublishMessage(ctx, project, topicShort, data, attributes)
}
