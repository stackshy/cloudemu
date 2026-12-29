package driver

import (
	"cmp"
	"context"
)

// GCPMessages is the optional capability behind the rules of Firebase Cloud
// Messaging.
type GCPMessages interface {
	// CheckMessageTarget requires a message to name exactly one token, topic or
	// condition.
	CheckMessageTarget(ctx context.Context, token, topic, condition string) error
}

// GCPMessageTopic returns the topic a message is published to. A message to a
// token or a condition names none and goes to one topic all of them share.
func GCPMessageTopic(topic string) string {
	return cmp.Or(topic, "_fcm_token_target")
}
