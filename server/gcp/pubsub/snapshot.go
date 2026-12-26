package pubsub

import (
	"net/http"
	"sort"
	"strconv"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/projectctx"
)

// snapshotTTL is the longest a snapshot can live after its creation.
const snapshotTTL = 7 * day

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
	case http.MethodPatch:
		h.patchSnapshot(w, r, project, name)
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

	subShort := shortName(body.Subscription)
	if subShort == "" {
		writeError(w, http.StatusBadRequest, reasonInvalidArgument, "invalid subscription "+strconv.Quote(body.Subscription)+
			": it is required, in the form projects/{project}/subscriptions/{subscription}")

		return
	}

	key := h.keyFor(project, name)

	if err := checkLabels(body.Labels); err != nil {
		writeErr(w, err)
		return
	}

	h.mu.Lock()
	h.sweepSnapshotsLocked(h.now())

	sub, ok := h.subs[h.refKeyIn(project, body.Subscription)]
	if !ok {
		h.mu.Unlock()
		writeError(w, http.StatusNotFound, reasonNotFound, "subscription "+subShort+" not found")

		return
	}

	if _, exists := h.snapshots[key]; exists {
		h.mu.Unlock()
		writeError(w, http.StatusConflict, reasonAlreadyExists, "snapshot "+name+" already exists")

		return
	}

	// The lifetime is 7 days minus the age of the oldest unacked message.
	now := h.now()
	lifetime := snapshotTTL - h.oldestUnackedAge(sub, now)

	if lifetime < minSnapshotLifetime {
		h.mu.Unlock()
		writeError(w, http.StatusBadRequest, reasonFailedPrecondition,
			"the subscription's backlog is too old: the snapshot would expire in less than 1 hour")

		return
	}

	snap := &snapState{
		topic:      sub.topic,
		end:        sub.end,
		acked:      copyIntSet(sub.acked),
		labels:     body.Labels,
		createTime: now,
		expireTime: now.Add(lifetime),
	}
	h.snapshots[key] = snap
	out := snapshotJSON(project, name, snap)
	h.mu.Unlock()

	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) getSnapshot(w http.ResponseWriter, project, name string) {
	h.mu.Lock()
	h.sweepSnapshotsLocked(h.now())
	snap, ok := h.snapshots[h.keyFor(project, name)]

	var out snapshot
	if ok {
		out = snapshotJSON(project, name, snap)
	}
	h.mu.Unlock()

	if !ok {
		writeError(w, http.StatusNotFound, reasonNotFound, "snapshot "+name+" not found")
		return
	}

	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) patchSnapshot(w http.ResponseWriter, r *http.Request, project, name string) {
	var req updateSnapshotRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	masks, err := maskFromRequest(r, req.UpdateMask, "Snapshot", isSnapshotField)
	if err != nil {
		writeErr(w, err)
		return
	}

	out, err := h.updateSnapshot(project, name, &req.Snapshot, masks)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, out)
}

// updateSnapshot applies the masked fields to a copy and stores it only when
// every one of them is valid.
func (h *Handler) updateSnapshot(project, name string, src *snapshot, masks []string) (snapshot, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.sweepSnapshotsLocked(h.now())

	snap, ok := h.snapshots[h.keyFor(project, name)]
	if !ok {
		return snapshot{}, cerrors.Newf(cerrors.NotFound, "snapshot %s not found", name)
	}

	next := *snap
	if err := applySnapshotMask(&next, src, masks); err != nil {
		return snapshot{}, err
	}

	*snap = next

	return snapshotJSON(project, name, snap), nil
}

// applySnapshotMask validates the masked fields of src and merges them into dst.
// Only labels and expireTime can be updated.
func applySnapshotMask(dst *snapState, src *snapshot, masks []string) error {
	for _, m := range masks {
		switch m {
		case maskLabels:
			if err := checkLabels(src.Labels); err != nil {
				return err
			}

			dst.labels = copyLabels(src.Labels)
		case maskExpireTime:
			t, err := time.Parse(time.RFC3339Nano, src.ExpireTime)
			if err != nil {
				return invalidArg("invalid snapshot.expireTime %q: it must be an RFC 3339 timestamp", src.ExpireTime)
			}

			if latest := dst.createTime.Add(snapshotTTL); t.After(latest) {
				return invalidArg("invalid snapshot.expireTime %q: a snapshot lives at most 7 days, until %s",
					src.ExpireTime, latest.UTC().Format(time.RFC3339Nano))
			}

			dst.expireTime = t.UTC()
		default:
			return invalidArg("field %q of a snapshot cannot be updated: only labels and expireTime can", m)
		}
	}

	return nil
}

// isSnapshotField reports whether name is a field of the Snapshot resource.
func isSnapshotField(name string) bool {
	switch name {
	case maskName, maskTopic, maskLabels, maskExpireTime:
		return true
	}

	return false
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
		if p, snapName, _ := projectctx.Split(key); p == project {
			items = append(items, snapshotJSON(project, snapName, snap))
		}
	}
	h.mu.Unlock()

	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })

	page, ok := pageOf(w, r, items)
	if !ok {
		return
	}

	writeJSON(w, http.StatusOK, listSnapshotsResponse{Snapshots: page.Items, NextPageToken: page.NextPageToken})
}

func (h *Handler) listTopicSnapshots(w http.ResponseWriter, r *http.Request, project, topicShort string) {
	if _, err := h.findQueueByName(r, topicShort); err != nil {
		writeErr(w, err)
		return
	}

	h.mu.Lock()
	h.sweepSnapshotsLocked(h.now())
	names := make([]string, 0)

	topicKey := h.keyFor(project, topicShort)

	for key, snap := range h.snapshots {
		if snap.topic == topicKey && snap.end == nil {
			snapProject, snapName, _ := projectctx.Split(key)
			names = append(names, snapshotName(snapProject, snapName))
		}
	}
	h.mu.Unlock()

	sort.Strings(names)

	page, ok := pageOf(w, r, names)
	if !ok {
		return
	}

	writeJSON(w, http.StatusOK, listTopicSnapshotsResponse{Snapshots: page.Items, NextPageToken: page.NextPageToken})
}

// seek rewinds a subscription's ack cursor to a snapshot or a timestamp.
func (h *Handler) seek(w http.ResponseWriter, r *http.Request, name string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, reasonMethodNotAllowed, "method not allowed")
		return
	}

	var req seekRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	if req.Time != nil && req.Snapshot != nil {
		writeError(w, http.StatusBadRequest, reasonInvalidArgument,
			"oneof field 'target' is already set: only one of time and snapshot may be specified")

		return
	}

	status, reason, msg := h.applySeek(r, name, req)
	if status != http.StatusOK {
		writeError(w, status, reason, msg)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{})
}

// applySeek mutates the subscription's ack cursor and reports the HTTP outcome.
func (h *Handler) applySeek(r *http.Request, name string, req seekRequest) (status int, reason, msg string) {
	h.mu.Lock()
	defer h.mu.Unlock()

	sub, ok := h.subs[h.key(r, name)]
	if !ok {
		return http.StatusNotFound, reasonNotFound, "subscription " + name + " not found"
	}

	switch {
	case req.Snapshot != nil && *req.Snapshot != "":
		h.sweepSnapshotsLocked(h.now())

		snap, sok := h.snapshots[h.refKeyIn(projectctx.ProjectOr(r.Context(), h.defaultProject), *req.Snapshot)]
		if !sok {
			return http.StatusNotFound, reasonNotFound, "snapshot not found"
		}

		if snap.topic != sub.topic || endOr(snap.end) != endOr(sub.end) {
			return http.StatusBadRequest, reasonFailedPrecondition, "the snapshot's topic does not match the subscription's topic"
		}

		sub.acked = copyIntSet(snap.acked)
	case req.Time != nil && *req.Time != "":
		t, err := time.Parse(time.RFC3339Nano, *req.Time)
		if err != nil {
			return http.StatusBadRequest, reasonInvalidArgument, "invalid time: " + err.Error()
		}

		h.seekToTime(sub, t)
	default:
		return http.StatusBadRequest, reasonInvalidArgument, "seek requires time or snapshot"
	}

	sub.outstanding = make(map[string]*lease)
	sub.notBefore = make(map[int]time.Time)
	// A seek restarts delivery attempt counting.
	sub.deliveryAttempts = make(map[int]int)

	return http.StatusOK, "", ""
}

// seekToTime acks everything published before t and makes retained messages
// published from t on unacked again. Acked messages that were not retained stay
// acked. The caller holds h.mu.
func (h *Handler) seekToTime(sub *subState, t time.Time) {
	ts, ok := h.topics[sub.topic]
	if !ok {
		return
	}

	now := h.now()

	for i := ts.base; i < ts.end(); i++ {
		published := ts.at(i).publishTime

		switch {
		case published.Before(t):
			sub.acked[i] = true
		case sub.replayable(ts, i, now.Sub(published)):
			delete(sub.acked, i)
		}
	}
}

func snapshotJSON(project, name string, snap *snapState) snapshot {
	topicProject, topicShort, _ := projectctx.Split(snap.topic)

	return snapshot{
		Name:       snapshotName(project, name),
		Topic:      topicName(topicProject, topicShort),
		ExpireTime: snap.expireTime.Format(time.RFC3339Nano),
		Labels:     snap.labels,
	}
}

func copyIntSet(src map[int]bool) map[int]bool {
	dst := make(map[int]bool, len(src))
	for k, v := range src {
		dst[k] = v
	}

	return dst
}
