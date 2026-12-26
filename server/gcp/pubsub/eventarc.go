package pubsub

import (
	"context"
	"net/http"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/recursionguard"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// TriggerDeliverer receives the messages of the subscriptions Eventarc manages,
// reporting whether the trigger's destination accepted the message. message is
// the PubsubMessage JSON. routed is set for an event Eventarc itself put on the
// transport topic (see PublishEvent); any other message is a publisher's.
type TriggerDeliverer = interface {
	DeliverPubSub(ctx context.Context, trigger, topic, subscription string, message []byte, routed bool) bool
}

// SetTriggerDeliverer wires Eventarc, so a publish reaches the triggers
// subscribed to the topic.
func (h *Handler) SetTriggerDeliverer(d TriggerDeliverer) { h.ps.SetTriggerDeliverer(d) }

// TopicExists reports whether the topic, given by full resource name, exists.
func (h *Handler) TopicExists(ctx context.Context, topic string) bool {
	_, err := h.ps.GetTopic(scope.WithProject(ctx, scope.FromPath(topic)), shortName(topic))

	return err == nil
}

// CreateManagedTopic creates a topic for Eventarc.
func (h *Handler) CreateManagedTopic(ctx context.Context, topic string) error {
	ctx = scope.WithProject(ctx, scope.FromPath(topic))

	_, err := h.ps.CreateTopic(ctx, shortName(topic), &mqdriver.PubSubTopicSettings{})
	if err != nil && !cerrors.IsAlreadyExists(err) {
		return err
	}

	return nil
}

// CreateManagedSubscription subscribes an Eventarc trigger to a topic.
func (h *Handler) CreateManagedSubscription(ctx context.Context, subscriptionRef, topic, trigger string) error {
	if !h.TopicExists(ctx, topic) {
		return cerrors.Newf(cerrors.NotFound, "Resource '%s' was not found", topic)
	}

	err := h.ps.AddTriggerSubscription(subscriptionRef, topic, trigger)
	if cerrors.IsAlreadyExists(err) {
		return cerrors.Newf(cerrors.AlreadyExists, "Resource '%s' already exists", subscriptionRef)
	}

	return err
}

// DeleteManagedTopic removes a topic Eventarc created. A topic that is already
// gone is left alone.
func (h *Handler) DeleteManagedTopic(ctx context.Context, topic string) {
	_ = h.ps.DeleteTopic(scope.WithProject(ctx, scope.FromPath(topic)), shortName(topic))
}

// DeleteManagedSubscription removes a trigger's subscription.
func (h *Handler) DeleteManagedSubscription(ctx context.Context, subscriptionRef string) {
	_ = h.ps.DeleteSubscription(scope.WithProject(ctx, scope.FromPath(subscriptionRef)), shortName(subscriptionRef))
}

// PublishEvent publishes an event Eventarc routes through a trigger's transport
// topic, given by full resource name. The message is marked routed.
func (h *Handler) PublishEvent(ctx context.Context, topic string, data []byte, attributes map[string]string) {
	h.publishEvent(ctx, scope.FromPath(topic), shortName(topic),
		&mqdriver.PubSubMessage{Data: string(data), Attributes: attributes, Routed: true})
}

// headerDepth is the delivery depth of a request made by an event destination,
// so a destination that publishes back to its own trigger's topic stops at the
// recursion limit.
func headerDepth(r *http.Request) int {
	if d, err := strconv.Atoi(r.Header.Get(recursionguard.DepthHeader)); err == nil && d > 0 {
		return d
	}

	return recursionguard.Depth(r.Context())
}
