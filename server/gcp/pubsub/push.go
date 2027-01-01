package pubsub

import (
	"time"

	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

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
