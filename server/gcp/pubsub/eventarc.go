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

// The backoff and retention Eventarc sets on the subscriptions it creates for
// triggers: an event is retried for 24 hours.
const (
	triggerRetryPolicy = `{"minimumBackoff":"10s","maximumBackoff":"600s"}`
	triggerRetention   = "86400s"
)

// TriggerDeliverer receives the messages of the subscriptions Eventarc manages,
// reporting whether the trigger's destination accepted the message. message is
// the PubsubMessage JSON. routed is set for an event Eventarc itself put on the
// transport topic (see PublishEvent); any other message is a publisher's.
type TriggerDeliverer interface {
	DeliverPubSub(ctx context.Context, trigger, topic, subscription string, message []byte, routed bool) bool
}

// triggerJob is one message waiting to be delivered to a trigger, for the
// state generation it was queued in.
type triggerJob struct {
	sub string
	idx int
	gen uint64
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
		RetryPolicy: json.RawMessage(triggerRetryPolicy), MessageRetentionDuration: triggerRetention,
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

// PublishEvent publishes an event Eventarc routes through a trigger's transport
// topic, given by full resource name. The message is marked routed.
func (h *Handler) PublishEvent(ctx context.Context, topic string, data []byte, attributes map[string]string) {
	h.publishStored(ctx, projectctx.FromPath(topic), shortName(topic),
		&storedMessage{body: string(data), attributes: attributes, routed: true})
}

// Close stops trigger delivery: queued deliveries are dropped, the ones in
// flight are canceled and the workers exit. The serve binary closes the
// handler of a state it replaces on reset or restore.
func (h *Handler) Close() error {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.stopTriggersLocked()
	h.closed = true

	return nil
}

// stopTriggersLocked drops the queued and pending trigger deliveries of the
// current state and cancels the ones in flight. Workers finish the delivery
// they are on and exit, so the pool is idle and ready for the next state.
func (h *Handler) stopTriggersLocked() {
	h.triggerGen++
	h.triggerQueue = nil

	if h.triggerCancel != nil {
		h.triggerCancel()
		h.triggerCtx, h.triggerCancel = nil, nil
	}

	if h.retryTimer != nil {
		h.retryTimer.Stop()
		h.retryTimer = nil
	}

	for _, sub := range h.subs {
		sub.inflight = nil
	}
}

// deliveryCtxLocked is the context deliveries of the current state run under.
func (h *Handler) deliveryCtxLocked() context.Context {
	if h.triggerCtx == nil {
		h.triggerCtx, h.triggerCancel = context.WithCancel(context.Background())
	}

	return h.triggerCtx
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

		due, next := dueTriggerMessages(sub, ts, now)
		for _, idx := range due {
			if !h.enqueueTriggerLocked(key, sub, idx) {
				next = now
				break
			}

			queued = true
		}

		if !next.IsZero() {
			h.scheduleRetryLocked(next)
		}
	}

	h.startTriggerWorkersLocked()

	return queued
}

// dueTriggerMessages lists the messages of a trigger subscription that are
// waiting for a delivery attempt, and when the next one not listed is due (zero
// when none is). Expired messages are dropped.
func dueTriggerMessages(sub *subState, ts *topicState, now time.Time) (due []int, next time.Time) {
	leased := make(map[int]bool, len(sub.outstanding))
	for _, l := range sub.outstanding {
		leased[l.msgIdx] = true
	}

	for idx := ts.base; idx < ts.end() && idx < sub.endOr(); idx++ {
		if sub.acked[idx] || sub.inflight[idx] || leased[idx] {
			continue
		}

		if at := sub.notBefore[idx]; now.Before(at) {
			next = earliest(next, at)
			continue
		}

		if len(due) == maxRedeliveriesPerTick {
			return due, now
		}

		if !sub.holds(ts, now.Sub(ts.at(idx).publishTime)) {
			sub.acked[idx] = true
			continue
		}

		due = append(due, idx)
	}

	return due, next
}

// earliest is the earlier of two times, a zero next meaning none yet.
func earliest(next, at time.Time) time.Time {
	if next.IsZero() || at.Before(next) {
		return at
	}

	return next
}

// enqueueTriggerLocked queues one delivery unless it is already in flight or
// the queue is full; a message left out is picked up by a later Tick.
func (h *Handler) enqueueTriggerLocked(key string, sub *subState, idx int) bool {
	if h.closed || sub.inflight[idx] || len(h.triggerQueue) >= maxTriggerQueue {
		return false
	}

	if sub.inflight == nil {
		sub.inflight = make(map[int]bool)
	}

	sub.inflight[idx] = true
	h.triggerQueue = append(h.triggerQueue, triggerJob{sub: key, idx: idx, gen: h.triggerGen})

	return true
}

func (h *Handler) startTriggerWorkersLocked() {
	if h.triggers == nil || h.closed {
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
	ctx       context.Context //nolint:containedctx // the delivery's cancellable context
	trigger   string
	topic     string
	sub       string
	message   []byte
	routed    bool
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

		ctx := recursionguard.WithDepth(target.ctx, target.depth)
		accepted := target.deliverer.DeliverPubSub(ctx, target.trigger, target.topic, target.sub, target.message, target.routed)
		h.settleTrigger(job, accepted)
	}
}

// triggerTargetLocked resolves a queued job, dropping it when the message was
// acked, expired or its subscription is gone.
func (h *Handler) triggerTargetLocked(job triggerJob) (triggerTarget, bool) {
	sub, ok := h.subs[job.sub]
	if !ok || job.gen != h.triggerGen {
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
		deliverer: h.triggers, ctx: h.deliveryCtxLocked(), trigger: sub.trigger, topic: sub.cfg.Topic,
		sub: sub.cfg.Name, message: body, routed: stored.routed, depth: stored.depth,
	}, true
}

// settleTrigger acks an accepted message, and otherwise counts the attempt and
// schedules a retry or a dead letter forward.
func (h *Handler) settleTrigger(job triggerJob, accepted bool) {
	h.mu.Lock()

	if sub, ok := h.subs[job.sub]; ok && job.gen == h.triggerGen {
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
			h.scheduleRetryLocked(sub.notBefore[job.idx])
		}
	}

	h.mu.Unlock()

	h.flushDeadLetters(context.Background())
}

// minRetryDelay spaces retries of a subscription that has no backoff.
const minRetryDelay = time.Second

// scheduleRetryLocked arms the retry timer for a failed delivery due at, so
// retries also happen where nothing calls Tick (the Go library, or serve with
// --tick-interval 0). One timer serves every subscription: it fires for the
// earliest due retry and queues everything due by then.
func (h *Handler) scheduleRetryLocked(at time.Time) {
	now := h.now()
	if at.Before(now.Add(minRetryDelay)) {
		at = now.Add(minRetryDelay)
	}

	if h.closed || (h.retryTimer != nil && !h.retryAt.After(at)) {
		return
	}

	if h.retryTimer != nil {
		h.retryTimer.Stop()
	}

	gen := h.triggerGen
	h.retryAt = at
	h.retryTimer = time.AfterFunc(at.Sub(now), func() { h.retryFired(gen) })
}

func (h *Handler) retryFired(gen uint64) {
	h.mu.Lock()
	if gen != h.triggerGen {
		h.mu.Unlock()
		return
	}

	h.retryTimer = nil
	h.mu.Unlock()

	h.redeliverTriggers(h.now())
}
