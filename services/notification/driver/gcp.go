package driver

import "context"

// GCPMessage is a message of Firebase Cloud Messaging. Exactly one of Token,
// Topic and Condition says where it goes.
type GCPMessage struct {
	Token     string
	Topic     string
	Condition string
	Title     string // of the notification
	Body      string // of the notification
	Data      map[string]string
}

// GCPMessages is the optional capability behind the rules of Firebase Cloud
// Messaging.
type GCPMessages interface {
	// CheckMessageTarget requires a message to name exactly one token, topic or
	// condition.
	CheckMessageTarget(ctx context.Context, token, topic, condition string) error
	// SendMessage checks the target and publishes the message. A topic exists as
	// soon as something is sent to it.
	SendMessage(ctx context.Context, input GCPMessage) (*PublishOutput, error)
}
