package pubsub

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/recursionguard"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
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
	lease mqdriver.PubSubTriggerLease
	gen   uint64
}

// SetTriggerDeliverer wires Eventarc, so a publish reaches the triggers
// subscribed to the topic.
func (h *Handler) SetTriggerDeliverer(d TriggerDeliverer) {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.triggers = d
}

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
	h.publishStored(ctx, scope.FromPath(topic), shortName(topic),
		&mqdriver.PubSubMessage{Data: string(data), Attributes: attributes, Routed: true})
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

// DropDeliveries drops the trigger deliveries of a state that was replaced.
func (h *Handler) DropDeliveries() {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.stopTriggersLocked()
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

	h.ps.ReleaseTriggerLeases()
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

// Tick retries the trigger deliveries that are due and reports whether there was
// one. The serve scheduler calls it through the provider.
func (h *Handler) Tick(_ context.Context, now time.Time) bool {
	return h.queueTriggers(h.ps.TriggerSubscriptions(), now, maxRedeliveriesPerTick)
}

// queueTriggers queues up to limit messages of each trigger subscription that
// are due by now, and arms the retry timer for the next one it left out. It
// reports whether it queued any.
func (h *Handler) queueTriggers(subs []mqdriver.PubSubPushTarget, now time.Time, limit int) bool {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.closed {
		return false
	}

	queued := false

	for i := range subs {
		room := min(limit, maxTriggerQueue-len(h.triggerQueue))
		leases, next := h.ps.LeaseTriggerMessages(subs[i].Project, subs[i].Name, now, room)

		for _, l := range leases {
			h.triggerQueue = append(h.triggerQueue, triggerJob{lease: l, gen: h.triggerGen})
			queued = true
		}

		if !next.IsZero() {
			h.scheduleRetryLocked(next)
		}
	}

	h.startTriggerWorkersLocked()

	return queued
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
	to        *mqdriver.PubSubTriggerDelivery
	message   []byte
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

		to := target.to
		ctx := recursionguard.WithDepth(target.ctx, to.Message.Depth)
		accepted := target.deliverer.DeliverPubSub(ctx, to.Trigger, to.Topic, to.Subscription, target.message, to.Message.Routed)
		h.settleTrigger(job, accepted)
	}
}

// triggerTargetLocked resolves a queued job, with ok false when the message
// needs no delivery any more.
func (h *Handler) triggerTargetLocked(job triggerJob) (triggerTarget, bool) {
	if job.gen != h.triggerGen || h.triggers == nil {
		return triggerTarget{}, false
	}

	to, ok := h.ps.TriggerDelivery(job.lease)
	if !ok {
		return triggerTarget{}, false
	}

	body, err := json.Marshal(buildPubsubMessage(&to.Message))
	if err != nil {
		return triggerTarget{}, false
	}

	return triggerTarget{deliverer: h.triggers, ctx: h.deliveryCtxLocked(), to: to, message: body}, true
}

// settleTrigger records how a delivery ended and arms the retry timer when the
// message is due again.
func (h *Handler) settleTrigger(job triggerJob, accepted bool) {
	retryAt, pending := h.ps.SettleTriggerDelivery(context.Background(), job.lease, accepted)
	if !pending {
		return
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	if job.gen == h.triggerGen {
		h.scheduleRetryLocked(retryAt)
	}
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

	h.Tick(context.Background(), h.now())
}
