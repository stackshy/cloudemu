package pubsub

import (
	"net/http"
	"time"

	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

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
		h.getSnapshot(w, r, name)
	case http.MethodPatch:
		h.patchSnapshot(w, r, name)
	case http.MethodDelete:
		h.deleteSnapshot(w, r, name)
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

	snap, err := h.captureSnapshot(r, project, name, &body)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, snapshotJSON(snap))
}

// captureSnapshot hands the subscription's cursor to the backend, with no
// delivery or ack in between.
func (h *Handler) captureSnapshot(
	r *http.Request, project, name string, body *createSnapshotRequest,
) (*mqdriver.GCPSnapshot, error) {
	x, err := h.gcpExtras()
	if err != nil {
		return nil, err
	}

	cfg := mqdriver.GCPSnapshotConfig{Name: name, Subscription: body.Subscription, Labels: body.Labels}

	h.mu.Lock()
	defer h.mu.Unlock()

	if sub, ok := h.subs[h.refKeyIn(project, body.Subscription)]; ok {
		cursor := sub.cursor()
		cursor.OldestUnacked = h.oldestUnackedAge(sub, h.now())
		cfg.Cursor = &cursor
	}

	return x.CreateSnapshot(r.Context(), &cfg)
}

// cursor is the subscription's position in its topic's log. The caller holds
// h.mu for as long as it uses the result.
func (s *subState) cursor() mqdriver.GCPCursor {
	return mqdriver.GCPCursor{Topic: topicRef(s.topic), End: s.end, Acked: s.acked}
}

func (h *Handler) getSnapshot(w http.ResponseWriter, r *http.Request, name string) {
	x, err := h.gcpExtras()
	if err != nil {
		writeErr(w, err)
		return
	}

	snap, err := x.GetSnapshot(r.Context(), name)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, snapshotJSON(snap))
}

func (h *Handler) patchSnapshot(w http.ResponseWriter, r *http.Request, name string) {
	var req updateSnapshotRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	x, err := h.gcpExtras()
	if err != nil {
		writeErr(w, err)
		return
	}

	masks, err := h.maskFromRequest(r, req.UpdateMask, "Snapshot")
	if err != nil {
		writeErr(w, err)
		return
	}

	snap, err := x.UpdateSnapshot(r.Context(), name, &mqdriver.GCPSnapshotUpdate{
		Fields: masks, Labels: req.Snapshot.Labels, ExpireTime: req.Snapshot.ExpireTime,
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, snapshotJSON(snap))
}

func (h *Handler) deleteSnapshot(w http.ResponseWriter, r *http.Request, name string) {
	x, err := h.gcpExtras()
	if err == nil {
		err = x.DeleteSnapshot(r.Context(), name)
	}

	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{})
}

func (h *Handler) listSnapshots(w http.ResponseWriter, r *http.Request) {
	x, err := h.gcpExtras()
	if err != nil {
		writeErr(w, err)
		return
	}

	snaps, err := x.ListSnapshots(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}

	items := make([]snapshot, 0, len(snaps))
	for i := range snaps {
		items = append(items, snapshotJSON(&snaps[i]))
	}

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

	x, err := h.gcpExtras()
	if err != nil {
		writeErr(w, err)
		return
	}

	snaps, err := x.ListTopicSnapshots(topicRef(h.keyFor(project, topicShort)))
	if err != nil {
		writeErr(w, err)
		return
	}

	names := make([]string, 0, len(snaps))
	for i := range snaps {
		names = append(names, snapshotName(snaps[i].Project, snaps[i].Name))
	}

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

	if err := h.applySeek(r, name, req); err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{})
}

// applySeek moves the subscription's ack cursor to where the backend resolves
// the seek to.
func (h *Handler) applySeek(r *http.Request, name string, req seekRequest) error {
	seek := mqdriver.GCPSeek{Subscription: name, Time: req.Time, Snapshot: req.Snapshot}

	h.mu.Lock()
	defer h.mu.Unlock()

	sub, ok := h.subs[h.key(r, name)]
	if ok {
		cursor := sub.cursor()
		seek.Cursor = &cursor
	}

	target, err := h.resolveSeek(r, &seek)
	if err != nil {
		return err
	}

	if target.Acked != nil {
		sub.acked = target.Acked
	} else {
		h.seekToTime(sub, target.Time)
	}

	sub.outstanding = make(map[string]*lease)
	sub.notBefore = make(map[int]time.Time)
	// A seek restarts delivery attempt counting.
	sub.deliveryAttempts = make(map[int]int)

	return nil
}

// resolveSeek asks the backend for the target of a seek. Only a seek to a
// snapshot needs one with snapshots.
func (h *Handler) resolveSeek(r *http.Request, seek *mqdriver.GCPSeek) (*mqdriver.GCPSeekTarget, error) {
	target, err := h.rules().ResolveSeekTime(seek)
	if err != nil || target != nil {
		return target, err
	}

	x, err := h.gcpExtras()
	if err != nil {
		return nil, err
	}

	return x.ResolveSeek(r.Context(), seek)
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

func snapshotJSON(snap *mqdriver.GCPSnapshot) snapshot {
	return snapshot{
		Name:       snapshotName(snap.Project, snap.Name),
		Topic:      snap.Topic,
		ExpireTime: snap.ExpireTime.Format(time.RFC3339Nano),
		Labels:     snap.Labels,
	}
}
