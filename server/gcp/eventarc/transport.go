package eventarc

import "context"

// Transport manages the Pub/Sub resources Eventarc creates for triggers and
// channels. The pubsub handler implements it. Names are full resource names.
type Transport interface {
	// CheckTopic refuses a topic that does not exist.
	CheckTopic(ctx context.Context, topic string) error
	CreateManagedTopic(ctx context.Context, topic string) error
	// CreateManagedSubscription subscribes a trigger to topic. Pub/Sub delivers
	// the messages on it to the Eventarc provider under the trigger's name.
	CreateManagedSubscription(ctx context.Context, subscription, topic, trigger string) error
	DeleteManagedTopic(ctx context.Context, topic string)
	DeleteManagedSubscription(ctx context.Context, subscription string)
}

// SetTransport wires the Pub/Sub handler. Without it a trigger still names a
// transport topic, which is not created.
func (h *Handler) SetTransport(t Transport) { h.transport = t }
