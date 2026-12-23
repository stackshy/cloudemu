package pubsub

import (
	"context"
	"encoding/json"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// TriggerDeliverer receives the messages of the subscriptions Eventarc manages.
type TriggerDeliverer interface {
	DeliverPubSub(ctx context.Context, trigger, topic, subscription string, message []byte)
}

// SetTriggerDeliverer wires Eventarc, so a publish reaches the triggers
// subscribed to the topic.
func (h *Handler) SetTriggerDeliverer(d TriggerDeliverer) {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.triggers = d
}

func (h *Handler) findTopic(ctx context.Context, topic string) (*mqdriver.QueueInfo, error) {
	r := (&http.Request{}).WithContext(projectctx.WithProject(ctx, projectctx.FromPath(topic)))

	return h.findQueueByName(r, shortName(topic))
}

// TopicExists reports whether the topic, given by full resource name, exists.
func (h *Handler) TopicExists(ctx context.Context, topic string) bool {
	_, err := h.findTopic(ctx, topic)

	return err == nil
}

// CreateManagedTopic creates a topic for Eventarc.
func (h *Handler) CreateManagedTopic(ctx context.Context, topic string) error {
	ctx = projectctx.WithProject(ctx, projectctx.FromPath(topic))

	_, err := h.mq.CreateQueue(ctx, mqdriver.QueueConfig{Name: shortName(topic)})
	if err != nil && !cerrors.IsAlreadyExists(err) {
		return err
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	h.topicLog(h.keyFor(projectctx.FromPath(topic), shortName(topic)))

	return nil
}

// CreateManagedSubscription subscribes an Eventarc trigger to a topic.
func (h *Handler) CreateManagedSubscription(ctx context.Context, subscriptionRef, topic, trigger string) error {
	if !h.TopicExists(ctx, topic) {
		return cerrors.Newf(cerrors.NotFound, "Resource '%s' was not found", topic)
	}

	cfg := subscription{Name: subscriptionRef, Topic: topic, AckDeadlineSeconds: defaultAckDeadlineSeconds}
	applySubscriptionDefaults(&cfg)

	key := h.keyFor(projectctx.FromPath(subscriptionRef), shortName(subscriptionRef))

	h.mu.Lock()
	defer h.mu.Unlock()

	if _, exists := h.subs[key]; exists {
		return cerrors.Newf(cerrors.AlreadyExists, "Resource '%s' already exists", subscriptionRef)
	}

	h.newSub(key, h.keyFor(projectctx.FromPath(topic), shortName(topic)), &cfg, nil)
	h.subs[key].trigger = trigger

	return nil
}

// DeleteManagedTopic removes a topic Eventarc created. A topic that is already
// gone is left alone.
func (h *Handler) DeleteManagedTopic(ctx context.Context, topic string) {
	q, err := h.findTopic(ctx, topic)
	if err != nil || h.mq.DeleteQueue(ctx, q.URL) != nil {
		return
	}

	h.orphanSubscriptions(h.keyFor(projectctx.FromPath(topic), shortName(topic)))
}

// DeleteManagedSubscription removes a trigger's subscription.
func (h *Handler) DeleteManagedSubscription(_ context.Context, subscriptionRef string) {
	h.mu.Lock()
	defer h.mu.Unlock()

	delete(h.subs, h.keyFor(projectctx.FromPath(subscriptionRef), shortName(subscriptionRef)))
}

func (h *Handler) deliverTrigger(ctx context.Context, ps *pushSub, msg *pubsubMessage) bool {
	body, err := json.Marshal(msg)
	if err != nil || h.triggers == nil {
		return false
	}

	h.triggers.DeliverPubSub(ctx, ps.trigger, ps.topic, ps.fullName, body)

	return true
}
