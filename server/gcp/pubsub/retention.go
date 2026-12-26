package pubsub

import (
	"math"
	"time"

	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// topicLog is what a topic's message log holds at one moment. The provider owns
// the log; an index keeps naming the same message when older ones are dropped.
type topicLog struct {
	mqdriver.PubSubTopicLog
}

// topicLog reads the log of the topic with that store key. It is empty for a
// topic nothing was published to.
func (h *Handler) topicLog(topicKey string) topicLog {
	project, name, _ := scope.Split(topicKey)

	return topicLog{h.ps.TopicLog(project, name)}
}

const (
	// noEnd marks a subscription whose topic has not been deleted.
	noEnd = math.MaxInt

	// minSnapshotLifetime is the shortest lifetime a new snapshot may have
	// (https://cloud.google.com/pubsub/docs/replay-overview).
	minSnapshotLifetime = time.Hour
)

func (ts topicLog) end() int { return ts.Base + len(ts.Messages) }

func (ts topicLog) at(idx int) *mqdriver.PubSubMessage { return &ts.Messages[idx-ts.Base] }

func (ts topicLog) retention() time.Duration { return durationOr(ts.Retention, 0) }

// retains reports whether topic retention still covers a message of this age.
func (ts topicLog) retains(age time.Duration) bool {
	r := ts.retention()

	return r > 0 && age <= r
}

func (s *subState) retention() time.Duration {
	return durationOr(s.cfg.MessageRetentionDuration, defaultSubRetained)
}

// endOr is the first index this subscription will never receive: the log length
// at the time its topic was deleted.
func (s *subState) endOr() int {
	if s.end == nil {
		return noEnd
	}

	return *s.end
}

// holds reports whether a message of this age is still in the backlog: within
// the subscription's retention, or kept for it by topic retention.
func (s *subState) holds(ts topicLog, age time.Duration) bool {
	return age <= s.retention() || ts.retains(age)
}

// needs reports whether the subscription still has a use for message idx: an
// unacked backlog entry, or an acked one it was asked to retain.
func (s *subState) needs(ts topicLog, idx int, age time.Duration) bool {
	if idx >= s.endOr() || !s.holds(ts, age) {
		return false
	}

	return !s.acked[idx] || (s.cfg.RetainAckedMessages && idx >= s.start)
}

// replayable reports whether a seek to a time may make message idx unacked
// again: it needs topic retention, or retain_acked_messages on a message the
// subscription was attached for.
func (s *subState) replayable(ts topicLog, idx int, age time.Duration) bool {
	if ts.retains(age) {
		return true
	}

	return s.cfg.RetainAckedMessages && idx >= s.start && age <= s.retention()
}

// pruneLocked drops messages from the head of a topic log once no subscription,
// snapshot or topic retention can reach them again. A topic without
// subscriptions keeps messages only under topic retention. The caller holds h.mu.
func (h *Handler) pruneLocked(topicKey string) {
	ts := h.topicLog(topicKey)
	now := h.now()
	h.sweepSnapshotsLocked(now)

	subs, snaps := h.consumersLocked(topicKey)
	to := ts.Base

	for to < ts.end() && !needed(ts, subs, snaps, to, now.Sub(ts.at(to).PublishTime)) {
		to++
	}

	if to == ts.Base {
		return
	}

	project, name, _ := scope.Split(topicKey)
	h.ps.TrimTopicLog(project, name, to)

	forget(ts.Base, to, subs, snaps)
}

// consumersLocked returns the attached subscriptions and the snapshots of a
// topic. The caller holds h.mu.
func (h *Handler) consumersLocked(topicKey string) (subs []*subState, snaps []*snapState) {
	for _, s := range h.subs {
		if s.topic == topicKey && !s.cfg.Detached {
			subs = append(subs, s)
		}
	}

	for _, s := range h.snapshots {
		if s.topic == topicKey {
			snaps = append(snaps, s)
		}
	}

	return subs, snaps
}

func needed(ts topicLog, subs []*subState, snaps []*snapState, idx int, age time.Duration) bool {
	if ts.retains(age) || heldBySnapshot(snaps, idx) {
		return true
	}

	for _, s := range subs {
		if s.needs(ts, idx, age) {
			return true
		}
	}

	return false
}

func heldBySnapshot(snaps []*snapState, idx int) bool {
	for _, s := range snaps {
		if !s.acked[idx] {
			return true
		}
	}

	return false
}

// forget deletes the cursor entries of the pruned range [from, to) so ack maps
// stay bounded.
func forget(from, to int, subs []*subState, snaps []*snapState) {
	for _, s := range subs {
		for idx := from; idx < to; idx++ {
			delete(s.acked, idx)
			delete(s.deliveryAttempts, idx)
			delete(s.notBefore, idx)
		}

		for id, l := range s.outstanding {
			if l.msgIdx < to {
				delete(s.outstanding, id)
			}
		}
	}

	for _, s := range snaps {
		for idx := from; idx < to; idx++ {
			delete(s.acked, idx)
		}
	}
}

// sweepSnapshotsLocked removes expired snapshots. The caller holds h.mu.
func (h *Handler) sweepSnapshotsLocked(now time.Time) {
	for key, s := range h.snapshots {
		if now.After(s.expireTime) {
			delete(h.snapshots, key)
		}
	}
}

// oldestUnackedAge is the age of the oldest message still in the backlog.
func (h *Handler) oldestUnackedAge(sub *subState, now time.Time) time.Duration {
	ts := h.topicLog(sub.topic)

	for idx := ts.Base; idx < ts.end() && idx < sub.endOr(); idx++ {
		age := now.Sub(ts.at(idx).PublishTime)
		if !sub.acked[idx] && sub.holds(ts, age) {
			return age
		}
	}

	return 0
}
