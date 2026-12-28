package driver

import "context"

// The names of the two shared access keys of an Event Grid topic or domain.
const (
	EventGridKey1 = "key1"
	EventGridKey2 = "key2"
)

// EventGridTopicKeys reads and rotates the shared access keys of an Azure Event
// Grid topic, which is an event bus of the portable driver. It is consumed
// through an optional interface. An absent topic returns NotFound.
type EventGridTopicKeys interface {
	// TopicKeys returns the shared access keys of a topic.
	TopicKeys(ctx context.Context, topic string) (*EventGridKeys, error)
	// RegenerateTopicKey rotates key1 or key2 and returns both keys.
	RegenerateTopicKey(ctx context.Context, topic, keyName string) (*EventGridKeys, error)
}

// EventGridKeys are the two shared access keys of a topic or domain.
type EventGridKeys struct {
	Key1 string
	Key2 string
}
