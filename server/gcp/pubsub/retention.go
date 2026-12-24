package pubsub

import (
	"math"
	"time"
)

// A topic keeps one append-only log. Indices are stable sequence numbers:
// messages[i] has index base+i, so pruning the head does not move cursors.

const (
	// noEnd marks a subscription whose topic has not been deleted.
	noEnd = math.MaxInt

	// minSnapshotLifetime is the shortest lifetime a new snapshot may have
	// (https://cloud.google.com/pubsub/docs/replay-overview).
	minSnapshotLifetime = time.Hour
)

func (ts *topicState) end() int { return ts.base + len(ts.messages) }

func (ts *topicState) at(idx int) *storedMessage { return &ts.messages[idx-ts.base] }

func (ts *topicState) retention() time.Duration { return durationOr(ts.msgRetentionDuration, 0) }

// retains reports whether topic retention still covers a message of this age.
func (ts *topicState) retains(age time.Duration) bool {
	r := ts.retention()

	return r > 0 && age <= r
}

func (s *subState) retention() time.Duration {
	return durationOr(s.cfg.MessageRetentionDuration, defaultSubRetained)
}

// endOr is the first index this subscription will never receive: the log length
// at the time its topic was deleted.
func (s *subState) endOr() int { return endOr(s.end) }

// endOr is the log length at which a topic was deleted, or noEnd while it exists.
func endOr(end *int) int {
	if end == nil {
		return noEnd
	}

	return *end
}

// holds reports whether a message of this age is still in the backlog: within
// the subscription's retention, or kept for it by topic retention.
func (s *subState) holds(ts *topicState, age time.Duration) bool {
	return age <= s.retention() || ts.retains(age)
}

// needs reports whether the subscription still has a use for message idx: an
// unacked backlog entry, or an acked one it was asked to retain.
func (s *subState) needs(ts *topicState, idx int, age time.Duration) bool {
	if idx >= s.endOr() || !s.holds(ts, age) {
		return false
	}

	return !s.acked[idx] || (s.cfg.RetainAckedMessages && idx >= s.start)
}

// replayable reports whether a seek to a time may make message idx unacked
// again: it needs topic retention, or retain_acked_messages on a message the
// subscription was attached for.
func (s *subState) replayable(ts *topicState, idx int, age time.Duration) bool {
	if ts.retains(age) {
		return true
	}

	return s.cfg.RetainAckedMessages && idx >= s.start && age <= s.retention()
}

// pruneLocked drops messages from the head of a topic log once no subscription,
// snapshot or topic retention can reach them again. A topic without
// subscriptions keeps messages only under topic retention. The caller holds h.mu.
func (h *Handler) pruneLocked(topicKey string) {
	ts, ok := h.topics[topicKey]
	if !ok {
		return
	}

	now := h.now()
	h.sweepSnapshotsLocked(now)

	subs, snaps := h.consumersLocked(topicKey)
	n := 0

	for n < len(ts.messages) && !needed(ts, subs, snaps, ts.base+n, now.Sub(ts.messages[n].publishTime)) {
		n++
	}

	if n == 0 {
		return
	}

	// Reslice instead of copying the log: the next append that outgrows the
	// array moves only the live messages. clear releases the payloads now.
	clear(ts.messages[:n])
	ts.messages = ts.messages[n:]
	ts.base += n

	forget(ts.base-n, ts.base, subs, snaps)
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

func needed(ts *topicState, subs []*subState, snaps []*snapState, idx int, age time.Duration) bool {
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
	ts, ok := h.topics[sub.topic]
	if !ok {
		return 0
	}

	for idx := ts.base; idx < ts.end() && idx < sub.endOr(); idx++ {
		age := now.Sub(ts.at(idx).publishTime)
		if !sub.acked[idx] && sub.holds(ts, age) {
			return age
		}
	}

	return 0
}
