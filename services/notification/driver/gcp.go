package driver

import "context"

// GCPMessages is the optional capability behind the rules of Firebase Cloud
// Messaging.
type GCPMessages interface {
	// CheckMessageTarget requires a message to name exactly one token, topic or
	// condition.
	CheckMessageTarget(ctx context.Context, token, topic, condition string) error
}
