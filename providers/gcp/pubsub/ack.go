package pubsub

import (
	"context"
	"maps"
	"strconv"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// defaultMaxDeliveryAttempts applies when a dead letter policy leaves the
// number out.
const defaultMaxDeliveryAttempts = 5

// deadLetter is a message on its way to a dead letter topic. It is collected
// under the lock and published once the lock is released.
type deadLetter struct {
	project string
	topic   string
	msg     driver.PubSubMessage
}

func (m *Mock) now() time.Time { return m.opts.Clock.Now().UTC() }

// Pull leases up to maxMessages messages for the subscription's ack deadline.
func (m *Mock) Pull(ctx context.Context, name string, maxMessages int) ([]driver.PubSubReceivedMessage, error) {
	if maxMessages <= 0 {
		return nil, invalidArg("max_messages must be a positive number")
	}

	now := m.now()
	key := m.subscriptionKey(ctx, name)

	// First, so a pull on a dead letter topic sees what just lapsed.
	m.expireLeases(ctx, now)

	var (
		out  []driver.PubSubReceivedMessage
		dead []deadLetter
	)

	m.addImplicitSubscription(key)

	err := m.subs.with(key, func(s *subscriptionState) error {
		if s.Settings.Detached {
			return cerrors.Newf(cerrors.FailedPrecondition, "subscription %s is detached", name)
		}

		out = m.deliver(s, maxMessages, now, &dead)

		return nil
	})

	m.forward(ctx, dead)

	return out, err
}

// addImplicitSubscription makes a subscription for the topic of the same name
// when there is none, so a client that treats the two as one can pull. It reads
// the topic from the start.
func (m *Mock) addImplicitSubscription(key string) {
	project, name, _ := scope.Split(key)

	m.subs.mu.Lock()
	defer m.subs.mu.Unlock()

	if _, ok := m.subs.byKey[key]; ok || !m.hasTopic(project, name) {
		return
	}

	s := &subscriptionState{
		Project: project, Name: name,
		Settings: driver.PubSubSubscriptionSettings{
			Topic: topicName(project, name), AckDeadlineSeconds: defaultAckDeadlineSeconds,
		},
		LogKey: key, CreateTime: m.now(),
	}
	s.fillMaps()

	m.subs.byKey[key] = s
}

// deliver leases the messages that are ready. Lapsed leases are swept first, so
// their messages are delivered again. The caller holds m.subs.mu.
//
// With message ordering, a message waits while an earlier one with the same key
// is outstanding or waits itself.
func (m *Mock) deliver(s *subscriptionState, maxMessages int, now time.Time, dead *[]deadLetter) []driver.PubSubReceivedMessage {
	log := m.topicLog(s.LogKey)
	m.sweepExpired(s, log, now, dead)

	leased := s.leased()
	held := map[string]bool{}

	hold := func(key string) {
		held[key] = s.Settings.EnableMessageOrdering && key != ""
	}

	// maxMessages comes from the caller, so it is no allocation size.
	var out []driver.PubSubReceivedMessage

	for idx := log.Base; idx < min(log.end(), s.endOr()) && len(out) < maxMessages; idx++ {
		if s.Acked[idx] {
			continue
		}

		msg := log.at(idx)

		if !s.wants(log, idx, now) {
			s.Acked[idx] = true
			continue
		}

		if held[msg.OrderingKey] {
			continue
		}

		if leased[idx] || now.Before(s.NotBefore[idx]) {
			hold(msg.OrderingKey)
			continue
		}

		// The attempts may already be spent if the dead letter policy was added
		// or tightened after them.
		if m.deadLetterSpent(s, log, idx, dead) {
			continue
		}

		hold(msg.OrderingKey)

		out = append(out, s.lease(msg, idx, now))
	}

	return out
}

// wants reports whether message idx is still to be delivered. One that is no
// longer retained is dropped, and one the filter rejects counts as
// acknowledged.
func (s *subscriptionState) wants(log topicView, idx int, now time.Time) bool {
	msg := log.at(idx)

	return s.holds(log, now.Sub(msg.PublishTime)) && (s.filter == nil || s.filter.eval(msg.Attributes))
}

// lease hands out message idx. The caller holds the lock.
func (s *subscriptionState) lease(msg *driver.PubSubMessage, idx int, now time.Time) driver.PubSubReceivedMessage {
	s.DeliveryAttempts[idx]++

	// The id counter moves past a restored state and never back, so an ack id
	// handed out before a restore names nothing after it.
	out := driver.PubSubReceivedMessage{AckID: idgen.GenerateID("ack-"), Message: *msg}
	out.Message.Attributes = maps.Clone(msg.Attributes)

	if s.Settings.DeadLetterPolicy != nil {
		out.DeliveryAttempt = s.DeliveryAttempts[idx]
	}

	s.Outstanding[out.AckID] = &lease{Index: idx, Deadline: now.Add(s.ackDeadline())}

	return out
}

func (s *subscriptionState) ackDeadline() time.Duration {
	return time.Duration(s.Settings.AckDeadlineSeconds) * time.Second
}

func (s *subscriptionState) leased() map[int]bool {
	out := make(map[int]bool, len(s.Outstanding))
	for _, l := range s.Outstanding {
		out[l.Index] = true
	}

	return out
}

// Acknowledge ends the leases the ack ids name.
func (m *Mock) Acknowledge(ctx context.Context, name string, ackIDs []string) (invalid []string, err error) {
	if len(ackIDs) == 0 {
		return nil, invalidArg("ackIds must not be empty")
	}

	err = m.subs.with(m.subscriptionKey(ctx, name), func(s *subscriptionState) error {
		invalid = s.eachLease(ackIDs, m.now(), func(id string, l *lease) {
			delete(s.Outstanding, id)
			s.ack(l.Index)
		})

		return nil
	})

	return invalid, err
}

// ModifyAckDeadline restarts the leases the ack ids name. A deadline of 0
// returns the messages: they are delivered again at once, or after the retry
// policy's backoff.
func (m *Mock) ModifyAckDeadline(ctx context.Context, name string, ackIDs []string, seconds int) (invalid []string, err error) {
	if len(ackIDs) == 0 {
		return nil, invalidArg("ackIds must not be empty")
	}

	if seconds < 0 || seconds > maxAckDeadlineSeconds {
		return nil, invalidArg("ackDeadlineSeconds must be between 0 and %d", maxAckDeadlineSeconds)
	}

	var dead []deadLetter

	err = m.subs.with(m.subscriptionKey(ctx, name), func(s *subscriptionState) error {
		now := m.now()
		log := m.topicLog(s.LogKey)

		invalid = s.eachLease(ackIDs, now, func(id string, l *lease) {
			if seconds == 0 {
				delete(s.Outstanding, id)
				m.deliveryFailed(s, log, l.Index, now, &dead)

				return
			}

			l.Deadline = now.Add(time.Duration(seconds) * time.Second)
		})

		return nil
	})

	m.forward(ctx, dead)

	return invalid, err
}

// eachLease runs fn on every live lease the ids name. On an exactly-once
// subscription it returns the ids that name none; elsewhere they are ignored,
// and a lapsed lease still counts until the message is delivered again.
func (s *subscriptionState) eachLease(ids []string, now time.Time, fn func(id string, l *lease)) (invalid []string) {
	for _, id := range ids {
		l, ok := s.Outstanding[id]

		switch {
		case ok && (!s.Settings.EnableExactlyOnceDelivery || !now.After(l.Deadline)):
			fn(id, l)
		case s.Settings.EnableExactlyOnceDelivery:
			invalid = append(invalid, id)
		}
	}

	return invalid
}

func (s *subscriptionState) ack(idx int) {
	s.Acked[idx] = true
	delete(s.DeliveryAttempts, idx)
	delete(s.NotBefore, idx)
}

// sweepExpired ends the leases whose deadline has passed and reports whether
// there was one. The caller holds m.subs.mu.
func (m *Mock) sweepExpired(s *subscriptionState, log topicView, now time.Time, dead *[]deadLetter) bool {
	swept := false

	for id, l := range s.Outstanding {
		if now.After(l.Deadline) {
			swept = true

			delete(s.Outstanding, id)
			m.deliveryFailed(s, log, l.Index, l.Deadline, dead)
		}
	}

	return swept
}

// deliveryFailed handles a returned message or a lapsed deadline at time from:
// the message is dead lettered, or delivered again after the backoff. The
// caller holds m.subs.mu.
func (m *Mock) deliveryFailed(s *subscriptionState, log topicView, idx int, from time.Time, dead *[]deadLetter) {
	if !m.deadLetterSpent(s, log, idx, dead) {
		s.backoff(idx, from)
	}
}

// backoff delays the redelivery of idx per the retry policy: exponential from
// the minimum, capped at the maximum, counted from when the delivery failed.
func (s *subscriptionState) backoff(idx int, from time.Time) {
	lo, hi, ok := backoffBounds(s.Settings.RetryPolicy)
	if !ok {
		return
	}

	d := lo
	for i := 1; i < s.DeliveryAttempts[idx] && d < hi; i++ {
		d *= 2
	}

	s.NotBefore[idx] = from.Add(min(d, hi))
}

// deadLetterSpent moves message idx to dead once its delivery attempts reach
// the policy's limit, and acknowledges it. While the dead letter topic does not
// exist the message stays. The caller holds m.subs.mu.
func (m *Mock) deadLetterSpent(s *subscriptionState, log topicView, idx int, dead *[]deadLetter) bool {
	p := s.Settings.DeadLetterPolicy
	if p == nil || p.DeadLetterTopic == "" || idx < log.Base || idx >= log.end() {
		return false
	}

	limit := p.MaxDeliveryAttempts
	if limit <= 0 {
		limit = defaultMaxDeliveryAttempts
	}

	attempts := s.DeliveryAttempts[idx]
	if attempts < limit {
		return false
	}

	project, topic := resourceRef(s.Project, p.DeadLetterTopic)
	if !m.hasTopic(project, topic) {
		return false
	}

	msg := log.at(idx)

	attrs := maps.Clone(msg.Attributes)
	if attrs == nil {
		attrs = map[string]string{}
	}

	attrs["CloudPubSubDeadLetterSourceDeliveryCount"] = strconv.Itoa(attempts)
	attrs["CloudPubSubDeadLetterSourceSubscription"] = s.Name
	attrs["CloudPubSubDeadLetterSourceSubscriptionProject"] = s.Project
	attrs["CloudPubSubDeadLetterSourceTopicPublishTime"] = msg.PublishTime.Format(time.RFC3339Nano)

	*dead = append(*dead, deadLetter{
		project: project, topic: topic,
		msg: driver.PubSubMessage{Data: msg.Data, Attributes: attrs, OrderingKey: msg.OrderingKey},
	})

	s.ack(idx)

	return true
}

// expireLeases ends the lapsed leases of the subscriptions with a dead letter
// policy, so their messages move on even if nobody pulls. It reports whether
// there was one.
func (m *Mock) expireLeases(ctx context.Context, now time.Time) bool {
	var dead []deadLetter

	swept := false

	m.subs.mu.Lock()

	for _, s := range m.subs.byKey {
		if s.Settings.DeadLetterPolicy != nil && len(s.Outstanding) > 0 {
			swept = m.sweepExpired(s, m.topicLog(s.LogKey), now, &dead) || swept
		}
	}

	m.subs.mu.Unlock()

	m.forward(ctx, dead)

	return swept
}

// forward publishes dead letters. The attached handler delivers them to the
// push subscriptions and triggers of their topics. The caller holds no lock.
func (m *Mock) forward(ctx context.Context, dead []deadLetter) {
	if len(dead) == 0 {
		return
	}

	m.mu.RLock()
	wire := m.wire
	m.mu.RUnlock()

	for i := range dead {
		d := &dead[i]
		added := m.AppendMessages(d.project, d.topic, []driver.PubSubMessage{d.msg})

		if wire != nil {
			wire.DeliverAdded(ctx, d.project, d.topic, &added)
		}
	}
}
