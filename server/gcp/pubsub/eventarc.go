package pubsub

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	"github.com/stackshy/cloudemu/v2/internal/recursionguard"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// Eventarc subscriptions are push subscriptions whose endpoint is a trigger.
// Delivery runs on a few workers, so a publish never waits for a destination.
// A message is acked only when the destination accepts it; otherwise it is
// retried after the subscription's backoff, from Tick, until it is accepted,
// dead lettered or expires.
const (
	maxTriggerWorkers      = 4
	maxTriggerQueue        = 4096
	maxRedeliveriesPerTick = 100
)

// triggerRetryPolicy is the backoff Eventarc sets on the subscriptions it
// creates for triggers.
const triggerRetryPolicy = `{"minimumBackoff":"10s","maximumBackoff":"600s"}`

// TriggerDeliverer receives the messages of the subscriptions Eventarc manages,
// reporting whether the trigger's destination accepted the message.
type TriggerDeliverer interface {
	DeliverPubSub(ctx context.Context, trigger, topic, subscription string, message []byte) bool
}

// triggerJob is one message waiting to be delivered to a trigger.
type triggerJob struct {
	sub string
	idx int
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

	cfg := subscription{
		Name: subscriptionRef, Topic: topic, AckDeadlineSeconds: defaultAckDeadlineSeconds,
		RetryPolicy: json.RawMessage(triggerRetryPolicy),
	}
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

// PublishEvent publishes a message to a topic given by full resource name. It
// carries the events Eventarc routes through a trigger's transport topic.
func (h *Handler) PublishEvent(ctx context.Context, topic string, data []byte, attributes map[string]string) {
	h.PublishMessage(ctx, projectctx.FromPath(topic), shortName(topic), data, attributes)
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

// queueTriggers schedules the first delivery of just-published messages to the
// trigger subscriptions among subs.
func (h *Handler) queueTriggers(subs []pushSub, msgs []publishedMessage) {
	h.mu.Lock()
	defer h.mu.Unlock()

	for i := range subs {
		sub, ok := h.subs[subs[i].name]
		if !ok || sub.trigger == "" {
			continue
		}

		for j := range msgs {
			h.enqueueTriggerLocked(subs[i].name, sub, msgs[j].idx)
		}
	}

	h.startTriggerWorkersLocked()
}

// redeliverTriggers queues the undelivered messages of every trigger
// subscription whose backoff has passed. It reports whether any was queued.
func (h *Handler) redeliverTriggers(now time.Time) bool {
	h.mu.Lock()
	defer h.mu.Unlock()

	queued := false

	for key, sub := range h.subs {
		if sub.trigger == "" || sub.cfg.Detached {
			continue
		}

		ts, ok := h.topics[sub.topic]
		if !ok {
			continue
		}

		for _, idx := range dueTriggerMessages(sub, ts, now) {
			queued = h.enqueueTriggerLocked(key, sub, idx) || queued
		}
	}

	h.startTriggerWorkersLocked()

	return queued
}

// dueTriggerMessages lists the messages of a trigger subscription that
// are waiting for a delivery attempt. Expired messages are dropped.
func dueTriggerMessages(sub *subState, ts *topicState, now time.Time) []int {
	leased := make(map[int]bool, len(sub.outstanding))
	for _, l := range sub.outstanding {
		leased[l.msgIdx] = true
	}

	var due []int

	for idx := ts.base; idx < ts.end() && idx < sub.endOr() && len(due) < maxRedeliveriesPerTick; idx++ {
		if sub.acked[idx] || sub.inflight[idx] || leased[idx] || now.Before(sub.notBefore[idx]) {
			continue
		}

		if !sub.holds(ts, now.Sub(ts.at(idx).publishTime)) {
			sub.acked[idx] = true
			continue
		}

		due = append(due, idx)
	}

	return due
}

// enqueueTriggerLocked queues one delivery unless it is already in flight or
// the queue is full; a message left out is picked up by a later Tick.
func (h *Handler) enqueueTriggerLocked(key string, sub *subState, idx int) bool {
	if sub.inflight[idx] || len(h.triggerQueue) >= maxTriggerQueue {
		return false
	}

	if sub.inflight == nil {
		sub.inflight = make(map[int]bool)
	}

	sub.inflight[idx] = true
	h.triggerQueue = append(h.triggerQueue, triggerJob{sub: key, idx: idx})

	return true
}

func (h *Handler) startTriggerWorkersLocked() {
	if h.triggers == nil {
		return
	}

	for h.triggerWorkers < maxTriggerWorkers && h.triggerWorkers < len(h.triggerQueue) {
		h.triggerWorkers++

		go h.runTriggerWorker()
	}
}

// triggerTarget is everything one delivery needs, read under h.mu.
type triggerTarget struct {
	deliverer TriggerDeliverer
	trigger   string
	topic     string
	sub       string
	message   []byte
	depth     int
}

// runTriggerWorker delivers queued messages until the queue is empty.
func (h *Handler) runTriggerWorker() {
	for {
		h.mu.Lock()

		if len(h.triggerQueue) == 0 {
			h.triggerWorkers--
			h.mu.Unlock()

			return
		}

		job := h.triggerQueue[0]
		h.triggerQueue = h.triggerQueue[1:]
		target, ok := h.triggerTargetLocked(job)
		h.mu.Unlock()

		if !ok {
			continue
		}

		ctx := recursionguard.WithDepth(context.Background(), target.depth)
		accepted := target.deliverer.DeliverPubSub(ctx, target.trigger, target.topic, target.sub, target.message)
		h.settleTrigger(job, accepted)
	}
}

// triggerTargetLocked resolves a queued job, dropping it when the message was
// acked, expired or its subscription is gone.
func (h *Handler) triggerTargetLocked(job triggerJob) (triggerTarget, bool) {
	sub, ok := h.subs[job.sub]
	if !ok {
		return triggerTarget{}, false
	}

	ts, ok := h.topics[sub.topic]
	if !ok || h.triggers == nil || sub.acked[job.idx] || job.idx < ts.base || job.idx >= ts.end() {
		delete(sub.inflight, job.idx)
		return triggerTarget{}, false
	}

	stored := ts.at(job.idx)

	body, err := json.Marshal(buildPubsubMessage(stored.id, stored))
	if err != nil {
		delete(sub.inflight, job.idx)
		return triggerTarget{}, false
	}

	return triggerTarget{
		deliverer: h.triggers, trigger: sub.trigger, topic: sub.cfg.Topic, sub: sub.cfg.Name,
		message: body, depth: stored.depth,
	}, true
}

// settleTrigger acks an accepted message, and otherwise counts the attempt and
// schedules a retry or a dead letter forward.
func (h *Handler) settleTrigger(job triggerJob, accepted bool) {
	h.mu.Lock()

	if sub, ok := h.subs[job.sub]; ok {
		delete(sub.inflight, job.idx)

		ts := h.topics[sub.topic]

		switch {
		case ts == nil || job.idx < ts.base:
		case accepted:
			sub.acked[job.idx] = true
			delete(sub.deliveryAttempts, job.idx)
			delete(sub.notBefore, job.idx)
		default:
			sub.deliveryAttempts[job.idx]++
			h.deliveryFailed(sub, job.idx, h.now())
		}
	}

	h.mu.Unlock()

	h.flushDeadLetters(context.Background())
}
