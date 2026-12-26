package pubsub

import (
	"maps"
	"time"

	"github.com/stackshy/cloudemu/v2/services/scope"
)

// minSnapshotLifetime is the shortest lifetime a new snapshot may have
// (https://cloud.google.com/pubsub/docs/replay-overview).
const minSnapshotLifetime = time.Hour

// prune drops messages from the head of a topic's log once no subscription,
// snapshot or topic retention can reach them again.
func (h *Handler) prune(project, topic string) {
	// The lock keeps a seek from bringing back messages while they are dropped.
	h.mu.Lock()
	defer h.mu.Unlock()

	h.sweepSnapshotsLocked(h.now())

	base := h.ps.TopicLog(project, topic).Base
	to := h.ps.NeededFrom(project, topic)
	key := scope.Key(project, topic)

	for _, s := range h.snapshots {
		if s.topic == key {
			to = s.firstUnacked(base, to)
		}
	}

	if to <= base {
		return
	}

	h.ps.TrimTopicLog(project, topic, to)

	for _, s := range h.snapshots {
		if s.topic == key {
			maps.DeleteFunc(s.acked, func(idx int, _ bool) bool { return idx < to })
		}
	}
}

// firstUnacked is the first index in [from, to) the snapshot holds, or to.
func (s *snapState) firstUnacked(from, to int) int {
	for idx := from; idx < to; idx++ {
		if !s.acked[idx] {
			return idx
		}
	}

	return to
}

// sweepSnapshotsLocked removes expired snapshots. The caller holds h.mu.
func (h *Handler) sweepSnapshotsLocked(now time.Time) {
	for key, s := range h.snapshots {
		if now.After(s.expireTime) {
			delete(h.snapshots, key)
		}
	}
}
