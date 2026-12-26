package pubsub

import (
	"maps"
	"math"
	"time"

	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

var _ driver.PubSubCursors = (*Mock)(nil)

// noEnd is the end of a subscription whose topic exists.
const noEnd = math.MaxInt

// topicView is what a topic's log holds at one moment.
type topicView struct{ driver.PubSubTopicLog }

func (m *Mock) topicLog(key string) topicView {
	project, name, _ := scope.Split(key)

	return topicView{m.TopicLog(project, name)}
}

func (l topicView) end() int { return l.Base + len(l.Messages) }

func (l topicView) at(idx int) *driver.PubSubMessage { return &l.Messages[idx-l.Base] }

// retains reports whether topic retention still covers a message of this age.
func (l topicView) retains(age time.Duration) bool {
	r := durationOr(l.Retention, 0)

	return r > 0 && age <= r
}

func (s *subscriptionState) retention() time.Duration {
	return durationOr(s.Settings.MessageRetentionDuration, defaultSubRetained)
}

func (s *subscriptionState) endOr() int {
	if s.End == nil {
		return noEnd
	}

	return *s.End
}

// holds reports whether a message of this age is still in the backlog: within
// the subscription's retention, or kept for it by topic retention.
func (s *subscriptionState) holds(log topicView, age time.Duration) bool {
	return age <= s.retention() || log.retains(age)
}

// needs reports whether the subscription still has a use for message idx: an
// unacknowledged one, or an acknowledged one it was asked to retain.
func (s *subscriptionState) needs(log topicView, idx int, age time.Duration) bool {
	if idx >= s.endOr() || !s.holds(log, age) {
		return false
	}

	return !s.Acked[idx] || (s.Settings.RetainAckedMessages && idx >= s.Start)
}

// replayable reports whether a seek to a time may return message idx to the
// backlog: topic retention covers it, or the subscription retains it and was
// there when it was published.
func (s *subscriptionState) replayable(log topicView, idx int, age time.Duration) bool {
	if log.retains(age) {
		return true
	}

	return s.Settings.RetainAckedMessages && idx >= s.Start && age <= s.retention()
}

// NeededFrom is the first index of a topic's log that a subscription or the
// topic's retention still needs.
//
//cloudemu:nointercept decides what TrimTopicLog drops; no Pub/Sub operation
func (m *Mock) NeededFrom(project, topic string) int {
	key := m.logKey(project, topic)

	m.subs.mu.Lock()
	defer m.subs.mu.Unlock()

	log, now := m.topicLog(key), m.now()

	var subs []*subscriptionState

	for _, s := range m.subs.byKey {
		if s.LogKey == key && !s.Settings.Detached {
			subs = append(subs, s)
		}
	}

	for idx := log.Base; idx < log.end(); idx++ {
		if age := now.Sub(log.at(idx).PublishTime); log.retains(age) || anyNeeds(subs, log, idx, age) {
			return idx
		}
	}

	return log.end()
}

func anyNeeds(subs []*subscriptionState, log topicView, idx int, age time.Duration) bool {
	for _, s := range subs {
		if s.needs(log, idx, age) {
			return true
		}
	}

	return false
}

// forgetBelow drops the cursor entries of trimmed messages, so the maps stay
// bounded.
func (s *subscriptions) forgetBelow(logKey string, before int) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, sub := range s.byKey {
		if sub.LogKey != logKey {
			continue
		}

		deleteBelow(sub.Acked, before)
		deleteBelow(sub.DeliveryAttempts, before)
		deleteBelow(sub.NotBefore, before)
		deleteBelow(sub.Triggering, before)

		maps.DeleteFunc(sub.Outstanding, func(_ string, l *lease) bool { return l.Index < before })
	}
}

func deleteBelow[V any](in map[int]V, before int) {
	maps.DeleteFunc(in, func(idx int, _ V) bool { return idx < before })
}

// SubscriptionTopic is the topic whose log a subscription reads.
//
//cloudemu:nointercept says which log to trim after a pull; no Pub/Sub operation
func (m *Mock) SubscriptionTopic(project, name string) (topicProject, topic string, ok bool) {
	ok = m.subs.with(m.logKey(project, name), func(s *subscriptionState) error {
		topicProject, topic, _ = scope.Split(s.LogKey)

		return nil
	}) == nil

	return topicProject, topic, ok
}

// SubscriptionCursor is a copy of what a subscription has acknowledged.
//
//cloudemu:nointercept a snapshot is made from it; no Pub/Sub operation
func (m *Mock) SubscriptionCursor(project, name string) (*driver.PubSubCursor, error) {
	var out *driver.PubSubCursor

	err := m.subs.with(m.logKey(project, name), func(s *subscriptionState) error {
		topicProject, topic, _ := scope.Split(s.LogKey)
		out = &driver.PubSubCursor{
			TopicProject: topicProject, Topic: topic, Acked: maps.Clone(s.Acked), OldestUnacked: m.oldestUnacked(s),
		}

		return nil
	})

	return out, err
}

func (m *Mock) oldestUnacked(s *subscriptionState) time.Duration {
	log, now := m.topicLog(s.LogKey), m.now()

	for idx := log.Base; idx < min(log.end(), s.endOr()); idx++ {
		if age := now.Sub(log.at(idx).PublishTime); !s.Acked[idx] && s.holds(log, age) {
			return age
		}
	}

	return 0
}

// SeekSubscription replaces what a subscription has acknowledged.
//
//cloudemu:nointercept moves the cursor for a seek the handler decides; WS2-50 adds the operation
func (m *Mock) SeekSubscription(project, name string, acked map[int]bool) error {
	return m.subs.with(m.logKey(project, name), func(s *subscriptionState) error {
		s.Acked = orEmpty(maps.Clone(acked))
		s.restart()

		return nil
	})
}

// SeekSubscriptionToTime acknowledges what was published before t and returns
// the retained messages published since to the backlog. An acknowledged message
// that was not retained stays acknowledged.
//
//cloudemu:nointercept moves the cursor for a seek the handler decides; WS2-50 adds the operation
func (m *Mock) SeekSubscriptionToTime(project, name string, t time.Time) error {
	return m.subs.with(m.logKey(project, name), func(s *subscriptionState) error {
		log, now := m.topicLog(s.LogKey), m.now()

		for idx := log.Base; idx < log.end(); idx++ {
			published := log.at(idx).PublishTime

			switch {
			case published.Before(t):
				s.Acked[idx] = true
			case s.replayable(log, idx, now.Sub(published)):
				delete(s.Acked, idx)
			}
		}

		s.restart()

		return nil
	})
}

// restart drops the leases and the delivery counts, as a seek does.
func (s *subscriptionState) restart() {
	s.Outstanding, s.NotBefore, s.DeliveryAttempts = map[string]*lease{}, map[int]time.Time{}, map[int]int{}
}
