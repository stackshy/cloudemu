package pubsub

import (
	"context"
	"strconv"
	"time"

	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// deadLetter is a message waiting to be published to its dead letter topic.
type deadLetter struct {
	project string
	topic   string
	msg     mqdriver.PubSubMessage
}

// deliveryFailed handles a nack or a lapsed ack deadline at time from.
// The caller holds h.mu.
func (h *Handler) deliveryFailed(sub *subState, idx int, from time.Time) {
	if !h.deadLetterSpent(sub, idx) {
		sub.backoff(idx, from)
	}
}

// deadLetterSpent queues message idx for the dead letter topic once its
// delivery attempts reach the limit, and acks it on the source subscription.
// While the dead letter topic does not exist the message stays on the source.
// The forwarded copy carries the CloudPubSubDeadLetterSource* attributes.
// The caller holds h.mu.
func (h *Handler) deadLetterSpent(sub *subState, idx int) bool {
	ref, maxAttempts, ok := parseDeadLetter(sub.cfg.DeadLetterPolicy)
	attempts := sub.deliveryAttempts[idx]

	if !ok || attempts < maxAttempts {
		return false
	}

	src := h.topicLog(sub.topic)
	if idx < src.Base || idx >= src.end() {
		return false
	}

	msg := *src.at(idx)
	subProject, _, _ := scope.Split(sub.topic)

	if p := scope.FromPath(sub.cfg.Name); p != "" {
		subProject = p
	}

	project := scope.FromPath(ref)
	if project == "" {
		project = subProject
	}

	if h.topicExists(context.Background(), project, shortName(ref)) != nil {
		return false
	}

	attrs := make(map[string]string, len(msg.Attributes))
	for k, v := range msg.Attributes {
		attrs[k] = v
	}

	attrs["CloudPubSubDeadLetterSourceDeliveryCount"] = strconv.Itoa(attempts)
	attrs["CloudPubSubDeadLetterSourceSubscription"] = shortName(sub.cfg.Name)
	attrs["CloudPubSubDeadLetterSourceSubscriptionProject"] = subProject
	attrs["CloudPubSubDeadLetterSourceTopicPublishTime"] = msg.PublishTime.Format(time.RFC3339Nano)

	h.deadLetters = append(h.deadLetters, deadLetter{
		project: project,
		topic:   shortName(ref),
		msg:     mqdriver.PubSubMessage{Data: msg.Data, Attributes: attrs, OrderingKey: msg.OrderingKey},
	})

	sub.acked[idx] = true
	delete(sub.deliveryAttempts, idx)
	delete(sub.notBefore, idx)

	return true
}

// Tick forwards the messages whose last delivery attempt lapsed by now, and
// retries the trigger deliveries that are due. The
// serve scheduler calls it through the provider.
func (h *Handler) Tick(ctx context.Context, now time.Time) bool {
	lapsed := h.expireDeadLetters(ctx, now)
	queued := h.redeliverTriggers(now)

	return lapsed || queued
}

// expireDeadLetters lapses overdue leases on subscriptions with a dead letter
// policy, so their messages move on even if those subscriptions are not pulled.
// It reports whether any lease lapsed.
func (h *Handler) expireDeadLetters(ctx context.Context, now time.Time) bool {
	h.mu.Lock()
	lapsed := false

	for _, sub := range h.subs {
		if len(sub.cfg.DeadLetterPolicy) > 0 {
			before := len(sub.outstanding)
			h.sweepExpired(sub, now)
			lapsed = lapsed || len(sub.outstanding) < before
		}
	}
	h.mu.Unlock()

	h.flushDeadLetters(ctx)

	return lapsed
}

// flushDeadLetters publishes the queued forwards through the normal publish
// path, so push subscriptions and triggers on the dead letter topic fire. The
// caller must not hold h.mu.
func (h *Handler) flushDeadLetters(ctx context.Context) {
	h.mu.Lock()
	queued := h.deadLetters
	h.deadLetters = nil
	h.mu.Unlock()

	for i := range queued {
		h.publishStored(ctx, queued[i].project, queued[i].topic, &queued[i].msg)
	}
}
