package pubsub

import (
	"context"
	"strconv"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/projectctx"
)

// deadLetter is a message waiting to be published to its dead letter topic.
type deadLetter struct {
	project string
	topic   string
	msg     storedMessage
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
// The forwarded copy carries the CloudPubSubDeadLetterSource* attributes.
// The caller holds h.mu.
func (h *Handler) deadLetterSpent(sub *subState, idx int) bool {
	ref, maxAttempts, ok := parseDeadLetter(sub.cfg.DeadLetterPolicy)
	attempts := sub.deliveryAttempts[idx]

	if !ok || attempts < maxAttempts {
		return false
	}

	src, ok := h.topics[sub.topic]
	if !ok || idx < src.base || idx >= src.end() {
		return false
	}

	msg := *src.at(idx)
	subProject, _, _ := projectctx.Split(sub.topic)

	if p := projectctx.FromPath(sub.cfg.Name); p != "" {
		subProject = p
	}

	attrs := make(map[string]string, len(msg.attributes))
	for k, v := range msg.attributes {
		attrs[k] = v
	}

	attrs["CloudPubSubDeadLetterSourceDeliveryCount"] = strconv.Itoa(attempts)
	attrs["CloudPubSubDeadLetterSourceSubscription"] = shortName(sub.cfg.Name)
	attrs["CloudPubSubDeadLetterSourceSubscriptionProject"] = subProject
	attrs["CloudPubSubDeadLetterSourceTopicPublishTime"] = msg.publishTime.Format(time.RFC3339Nano)

	project := projectctx.FromPath(ref)
	if project == "" {
		project = subProject
	}

	h.deadLetters = append(h.deadLetters, deadLetter{
		project: project,
		topic:   shortName(ref),
		msg:     storedMessage{body: msg.body, attributes: attrs, orderingKey: msg.orderingKey},
	})

	sub.acked[idx] = true
	delete(sub.deliveryAttempts, idx)
	delete(sub.notBefore, idx)

	return true
}

// expireDeadLetters lapses overdue leases on subscriptions with a dead letter
// policy, so their messages move on even if those subscriptions are not pulled.
func (h *Handler) expireDeadLetters(ctx context.Context) {
	h.mu.Lock()
	now := h.now()

	for _, sub := range h.subs {
		if len(sub.cfg.DeadLetterPolicy) > 0 {
			h.sweepExpired(sub, now)
		}
	}
	h.mu.Unlock()

	h.flushDeadLetters(ctx)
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
