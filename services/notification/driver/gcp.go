package driver

import "context"

// GCPDryRunMessageID identifies a successful FCM validation without delivery.
const GCPDryRunMessageID = "fake_message_id"

// GCPMessage is a message of Firebase Cloud Messaging. Exactly one of FID, Token,
// Topic and Condition says where it goes.
type GCPMessage struct {
	FID            string // Firebase installation ID
	Token          string
	Topic          string
	Condition      string
	Title          string // of the notification
	Body           string // of the notification
	Data           map[string]string
	AndroidData    map[string]string // overrides Data on Android
	ValidateOnly   bool              // validate without publishing
	MessageMissing bool              // the request omitted the message
}

// GCPMessages supports Firebase Cloud Messaging sends and validation.
type GCPMessages interface {
	// CheckMessageTarget requires exactly one token, topic or condition.
	CheckMessageTarget(ctx context.Context, token, topic, condition string) error
	// SendMessage validates the message and skips delivery for dry runs.
	// A real send creates the topic on first use.
	SendMessage(ctx context.Context, input GCPMessage) (*PublishOutput, error)
}
