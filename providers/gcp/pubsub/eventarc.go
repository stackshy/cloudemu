package pubsub

import (
	"context"
	"encoding/json"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/recursionguard"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// The backoff and retention Eventarc sets on the subscriptions it creates for
// triggers: an event is retried for 24 hours.
const (
	triggerMinimumBackoff = "10s"
	triggerMaximumBackoff = "600s"
	triggerRetention      = "86400s"
)

const (
	// maxRedeliveriesPerTick is how many messages of a subscription one Tick
	// queues.
	maxRedeliveriesPerTick = 100
	// minRetryDelay spaces the retries of a subscription that has no backoff.
	minRetryDelay = time.Second
)

// triggerDeliverer is the Eventarc handler. It reports whether the trigger's
// destination accepted the message.
type triggerDeliverer = interface {
	DeliverPubSub(ctx context.Context, trigger, topic, subscription string, message []byte, routed bool) bool
}

// SetTriggerDeliverer wires Eventarc, so a publish reaches the triggers
// subscribed to the topic.
func (m *Mock) SetTriggerDeliverer(d triggerDeliverer) {
	m.deliveries.mu.Lock()
	defer m.deliveries.mu.Unlock()

	m.deliveries.triggers = d
}

// queueTriggers queues up to limit messages of each trigger subscription that
// are due by now, and arms the retry for the next one it left out. It reports
// whether it queued any.
//
// A message is acked only when the trigger's destination accepts it. Otherwise
// it is retried after the subscription's backoff until it is accepted, dead
// lettered or expires.
func (m *Mock) queueTriggers(ctx context.Context, subs []driver.PubSubPushTarget, now time.Time, limit int) bool {
	to, _ := m.deliveries.receivers()
	if to == nil || m.deliveries.closed() {
		return false
	}

	queued := false

	for i := range subs {
		leases, next := m.LeaseTriggerMessages(subs[i].Project, subs[i].Name, now, limit)

		for j, l := range leases {
			if !m.deliveries.pool.Submit(func(ctx context.Context) { m.deliverToTrigger(ctx, to, l) }) {
				// The messages stay due, so the retry finds them again.
				m.refused(ctx, leases[j:])

				next = now

				break
			}

			queued = true
		}

		if !next.IsZero() {
			m.scheduleRetry(next)
		}
	}

	return queued
}

func (m *Mock) deliverToTrigger(ctx context.Context, to triggerDeliverer, l driver.PubSubTriggerLease) {
	d, ok := m.TriggerDelivery(l)
	if !ok {
		return
	}

	event, err := json.Marshal(newPushedMessage(&d.Message))
	if err != nil {
		return
	}

	accepted := to.DeliverPubSub(recursionguard.WithDepth(ctx, d.Message.Depth), d.Trigger, d.Topic, d.Subscription, event, d.Message.Routed)

	// The state that owns the message is gone.
	if ctx.Err() != nil {
		return
	}

	if retryAt, pending := m.SettleTriggerDelivery(ctx, l, accepted); pending {
		m.scheduleRetry(retryAt)
	}
}

// scheduleRetry arms the retry of a delivery that is due at, so retries also
// happen where nothing calls Tick (the Go library, or serve with
// --tick-interval 0). Only the earliest one is armed: it queues everything due
// by then.
func (m *Mock) scheduleRetry(at time.Time) {
	now := m.now()
	if first := now.Add(minRetryDelay); at.Before(first) {
		at = first
	}

	if !m.deliveries.armRetry(at) {
		return
	}

	m.deliveries.pool.After(at.Sub(now), func() {
		m.deliveries.retryFired(at)
		m.queueTriggers(m.deliveries.pool.Context(), m.TriggerSubscriptions(), m.now(), maxRedeliveriesPerTick)
	})
}

// AddTriggerSubscription subscribes an Eventarc trigger to a topic.
//
//cloudemu:nointercept Eventarc calls it while it creates a trigger; the client operation is CreateSubscription
func (m *Mock) AddTriggerSubscription(name, topic, trigger string) error {
	topicProject, topicShort := resourceRef(m.opts.ProjectID, topic)
	project, short := resourceRef(m.opts.ProjectID, name)

	settings := driver.PubSubSubscriptionSettings{
		Topic: topicName(topicProject, topicShort), AckDeadlineSeconds: defaultAckDeadlineSeconds,
		RetryPolicy:              &driver.PubSubRetryPolicy{MinimumBackoff: triggerMinimumBackoff, MaximumBackoff: triggerMaximumBackoff},
		MessageRetentionDuration: triggerRetention,
	}
	applyDefaults(&settings)

	_, err := m.addSubscription(scope.Key(topicProject, topicShort),
		&subscriptionState{Project: project, Name: short, Settings: settings, Trigger: trigger})

	return err
}

// TriggerSubscriptions lists the subscriptions triggers own.
//
//cloudemu:nointercept the trigger delivery loop reads them; no Pub/Sub operation
func (m *Mock) TriggerSubscriptions() []driver.PubSubPushTarget {
	return m.pushTargets(func(s *subscriptionState) bool { return s.Trigger != "" && !s.Settings.Detached })
}

// LeaseTriggerMessages leases the messages of a trigger subscription that wait
// for a delivery attempt. Expired ones are dropped.
//
//cloudemu:nointercept the trigger delivery loop takes its work from it; no Pub/Sub operation
func (m *Mock) LeaseTriggerMessages(
	project, subscription string, now time.Time, limit int,
) (leases []driver.PubSubTriggerLease, next time.Time) {
	_ = m.subs.with(m.logKey(project, subscription), func(s *subscriptionState) error {
		var due []int

		due, next = s.dueForTrigger(m.topicLog(s.LogKey), now, limit)

		for _, idx := range due {
			leases = append(leases, m.subs.leaseDelivery(s, idx))
		}

		return nil
	})

	return leases, next
}

func (s *subscriptionState) dueForTrigger(log topicView, now time.Time, limit int) (due []int, next time.Time) {
	leased := s.leased()

	for idx := log.Base; idx < min(log.end(), s.endOr()); idx++ {
		if s.Acked[idx] || s.Delivering[idx] != 0 || leased[idx] {
			continue
		}

		if at := s.NotBefore[idx]; now.Before(at) {
			next = earliest(next, at)
			continue
		}

		if len(due) >= limit {
			return due, now
		}

		if !s.holds(log, now.Sub(log.at(idx).PublishTime)) {
			s.Acked[idx] = true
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

// TriggerDelivery resolves a lease to the message and the trigger. It drops the
// lease of a message that was acknowledged or trimmed since.
//
//cloudemu:nointercept the trigger delivery loop reads its message through it; no Pub/Sub operation
func (m *Mock) TriggerDelivery(l driver.PubSubTriggerLease) (*driver.PubSubTriggerDelivery, bool) {
	var out *driver.PubSubTriggerDelivery

	_ = m.subs.with(m.logKey(l.Project, l.Subscription), func(s *subscriptionState) error {
		if s.Delivering[l.Index] != l.Token {
			return nil
		}

		log := m.topicLog(s.LogKey)
		if s.Acked[l.Index] || l.Index < log.Base || l.Index >= log.end() {
			delete(s.Delivering, l.Index)

			return nil
		}

		out = &driver.PubSubTriggerDelivery{
			Trigger: s.Trigger, Endpoint: pushEndpoint(s.Settings.PushConfig), Topic: s.Settings.Topic,
			Subscription: subscriptionName(s.Project, s.Name), Message: *log.at(l.Index),
		}

		return nil
	})

	return out, out != nil
}

// SettleTriggerDelivery ends a lease: an accepted message is acknowledged, and
// any other counts as a failed delivery.
//
//cloudemu:nointercept the trigger delivery loop reports to it; no Pub/Sub operation
func (m *Mock) SettleTriggerDelivery(ctx context.Context, l driver.PubSubTriggerLease, accepted bool) (retryAt time.Time, pending bool) {
	var dead []deadLetter

	_ = m.subs.with(m.logKey(l.Project, l.Subscription), func(s *subscriptionState) error {
		if s.Delivering[l.Index] != l.Token {
			return nil
		}

		delete(s.Delivering, l.Index)

		if accepted {
			s.ack(l.Index)

			return nil
		}

		s.DeliveryAttempts[l.Index]++
		m.deliveryFailed(s, m.topicLog(s.LogKey), l.Index, m.now(), &dead)

		retryAt, pending = s.NotBefore[l.Index], !s.Acked[l.Index]

		return nil
	})

	m.forward(ctx, dead)

	return retryAt, pending
}

// ReleaseTriggerLeases voids every trigger lease, so the messages are due again.
//
//cloudemu:nointercept the trigger delivery loop calls it when it stops; no Pub/Sub operation
func (m *Mock) ReleaseTriggerLeases() {
	m.subs.mu.Lock()
	defer m.subs.mu.Unlock()

	for _, s := range m.subs.byKey {
		clear(s.Delivering)
	}
}
