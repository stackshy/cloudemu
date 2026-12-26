package pubsub

import (
	"net/http"
	"sort"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/internal/pubsublimits"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const snapshotTTL = 7 * 24 * time.Hour

// ---------- Snapshots ----------

func (h *Handler) serveSnapshot(w http.ResponseWriter, r *http.Request, project, name, action string) {
	if action != "" {
		h.serveIam(w, r, resSnapshots, name, action)
		return
	}

	switch r.Method {
	case http.MethodPut:
		h.createSnapshot(w, r, project, name)
	case http.MethodGet:
		h.getSnapshot(w, project, name)
	case http.MethodDelete:
		h.deleteSnapshot(w, project, name)
	default:
		writeError(w, http.StatusMethodNotAllowed, reasonMethodNotAllowed, "method not allowed")
	}
}

func (h *Handler) createSnapshot(w http.ResponseWriter, r *http.Request, project, name string) {
	var body createSnapshotRequest
	if !decodeJSON(w, r, &body) {
		return
	}

	if rejectBadID(w, "snapshot", name) {
		return
	}

	if err := pubsublimits.CheckLabels(body.Labels); err != nil {
		writeErr(w, err)
		return
	}

	snap, err := h.addSnapshot(project, name, &body)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, snapshotJSON(project, name, snap))
}

func (h *Handler) addSnapshot(project, name string, body *createSnapshotRequest) (*snapState, error) {
	key := h.keyFor(project, name)
	now := h.now()

	h.mu.Lock()
	defer h.mu.Unlock()

	h.sweepSnapshotsLocked(now)

	cursor, err := h.ps.SubscriptionCursor(h.resourceRef(project, body.Subscription))
	if err != nil {
		return nil, err
	}

	if _, exists := h.snapshots[key]; exists {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "snapshot %s already exists", name)
	}

	// The lifetime is 7 days minus the age of the oldest unacked message.
	lifetime := snapshotTTL - cursor.OldestUnacked
	if lifetime < minSnapshotLifetime {
		return nil, cerrors.New(cerrors.FailedPrecondition,
			"the subscription's backlog is too old: the snapshot would expire in less than 1 hour")
	}

	snap := &snapState{
		topic:      scope.Key(cursor.TopicProject, cursor.Topic),
		acked:      cursor.Acked,
		labels:     body.Labels,
		createTime: now,
		expireTime: now.Add(lifetime),
	}
	h.snapshots[key] = snap

	return snap, nil
}

func (h *Handler) getSnapshot(w http.ResponseWriter, project, name string) {
	h.mu.Lock()
	h.sweepSnapshotsLocked(h.now())
	snap, ok := h.snapshots[h.keyFor(project, name)]
	h.mu.Unlock()

	if !ok {
		writeError(w, http.StatusNotFound, reasonNotFound, "snapshot "+name+" not found")
		return
	}

	writeJSON(w, http.StatusOK, snapshotJSON(project, name, snap))
}

func (h *Handler) deleteSnapshot(w http.ResponseWriter, project, name string) {
	key := h.keyFor(project, name)

	h.mu.Lock()
	_, ok := h.snapshots[key]
	delete(h.snapshots, key)
	h.mu.Unlock()

	if !ok {
		writeError(w, http.StatusNotFound, reasonNotFound, "snapshot "+name+" not found")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{})
}

func (h *Handler) listSnapshots(w http.ResponseWriter, r *http.Request, project string) {
	h.mu.Lock()
	h.sweepSnapshotsLocked(h.now())
	items := make([]snapshot, 0, len(h.snapshots))

	for key, snap := range h.snapshots {
		if p, snapName, _ := scope.Split(key); p == project {
			items = append(items, snapshotJSON(project, snapName, snap))
		}
	}
	h.mu.Unlock()

	page, err := pagination.PaginateSorted(items, func(a, b snapshot) bool { return a.Name < b.Name },
		r.URL.Query().Get("pageToken"), pageSize(r))
	if err != nil {
		writeError(w, http.StatusBadRequest, reasonInvalidArgument, "invalid pageToken")
		return
	}

	writeJSON(w, http.StatusOK, listSnapshotsResponse{Snapshots: page.Items, NextPageToken: page.NextPageToken})
}

func (h *Handler) listTopicSnapshots(w http.ResponseWriter, project, topicShort string) {
	h.mu.Lock()
	h.sweepSnapshotsLocked(h.now())
	names := make([]string, 0)

	topicKey := h.keyFor(project, topicShort)

	for key, snap := range h.snapshots {
		if snap.topic == topicKey {
			snapProject, snapName, _ := scope.Split(key)
			names = append(names, snapshotName(snapProject, snapName))
		}
	}
	h.mu.Unlock()

	sort.Strings(names)
	writeJSON(w, http.StatusOK, listTopicSnapshotsResponse{Snapshots: names})
}

// seek moves a subscription's cursor to a snapshot or a timestamp.
func (h *Handler) seek(w http.ResponseWriter, r *http.Request, name string) {
	var req seekRequest
	if !decodePost(w, r, &req) {
		return
	}

	writeEmpty(w, h.applySeek(scope.ProjectOr(r.Context(), h.defaultProject), name, &req))
}

func (h *Handler) applySeek(project, name string, req *seekRequest) error {
	// Under the lock, so prune does not drop what the seek brings back.
	h.mu.Lock()
	defer h.mu.Unlock()

	topicProject, topic, ok := h.ps.SubscriptionTopic(project, name)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "subscription %s not found", name)
	}

	switch {
	case req.Snapshot != "":
		h.sweepSnapshotsLocked(h.now())

		snap, ok := h.snapshots[scope.Key(h.resourceRef(project, req.Snapshot))]
		if !ok {
			return cerrors.New(cerrors.NotFound, "snapshot not found")
		}

		if snap.topic != scope.Key(topicProject, topic) {
			return cerrors.New(cerrors.FailedPrecondition, "the snapshot's topic does not match the subscription's topic")
		}

		return h.ps.SeekSubscription(project, name, snap.acked)
	case req.Time != "":
		t, err := time.Parse(time.RFC3339Nano, req.Time)
		if err != nil {
			return cerrors.Newf(cerrors.InvalidArgument, "invalid time: %v", err)
		}

		return h.ps.SeekSubscriptionToTime(project, name, t)
	default:
		return cerrors.New(cerrors.InvalidArgument, "seek requires time or snapshot")
	}
}

func snapshotJSON(project, name string, snap *snapState) snapshot {
	topicProject, topicShort, _ := scope.Split(snap.topic)

	return snapshot{
		Name:       snapshotName(project, name),
		Topic:      topicName(topicProject, topicShort),
		ExpireTime: snap.expireTime.Format(time.RFC3339Nano),
		Labels:     snap.labels,
	}
}
