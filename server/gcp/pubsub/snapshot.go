package pubsub

import (
	"net/http"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/pagination"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

func (h *Handler) serveSnapshot(w http.ResponseWriter, r *http.Request, name, action string) {
	if action != "" {
		h.serveIam(w, r, resSnapshots, name, action)
		return
	}

	switch r.Method {
	case http.MethodPut:
		h.createSnapshot(w, r, name)
	case http.MethodGet:
		snap, err := h.ps.GetSnapshot(r.Context(), name)
		writeSnapshot(w, snap, err)
	case http.MethodPatch:
		h.patchSnapshot(w, r, name)
	case http.MethodDelete:
		writeEmpty(w, h.ps.DeleteSnapshot(r.Context(), name))
	default:
		writeError(w, http.StatusMethodNotAllowed, reasonMethodNotAllowed, "method not allowed")
	}
}

func (h *Handler) patchSnapshot(w http.ResponseWriter, r *http.Request, name string) {
	var req updateSnapshotRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	in := &mqdriver.PubSubSnapshot{Labels: req.Snapshot.Labels}

	if req.Snapshot.ExpireTime != "" {
		t, err := time.Parse(time.RFC3339Nano, req.Snapshot.ExpireTime)
		if err != nil {
			writeError(w, http.StatusBadRequest, reasonInvalidArgument,
				"invalid snapshot.expireTime: it must be an RFC 3339 timestamp")
			return
		}

		in.ExpireTime = t
	}

	snap, err := h.ps.UpdateSnapshot(r.Context(), name, in, maskFromRequest(r, req.UpdateMask))
	writeSnapshot(w, snap, err)
}

func (h *Handler) createSnapshot(w http.ResponseWriter, r *http.Request, name string) {
	var body createSnapshotRequest
	if !decodeJSON(w, r, &body) {
		return
	}

	snap, err := h.ps.CreateSnapshot(r.Context(), name, body.Subscription, body.Labels)
	writeSnapshot(w, snap, err)
}

func (h *Handler) listSnapshots(w http.ResponseWriter, r *http.Request) {
	snaps, err := h.ps.ListSnapshots(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}

	page, ok := listPage(w, r, snaps, toSnapshot, func(s *snapshot) string { return s.Name })
	if !ok {
		return
	}

	writeJSON(w, http.StatusOK, listSnapshotsResponse{Snapshots: page.Items, NextPageToken: page.NextPageToken})
}

func (h *Handler) listTopicSnapshots(w http.ResponseWriter, r *http.Request, topicShort string) {
	snaps, err := h.ps.ListTopicSnapshots(r.Context(), topicShort)
	if err != nil {
		writeErr(w, err)
		return
	}

	sz, ok := pageSizeOrErr(w, r)
	if !ok {
		return
	}

	names := make([]string, 0, len(snaps))
	for i := range snaps {
		names = append(names, snapshotName(snaps[i].Project, snaps[i].Name))
	}

	page, err := pagination.KeyedPage(names, func(n string) []string { return []string{n} }, pagination.Ascending,
		r.URL.Query().Get("pageToken"), sz)
	if err != nil {
		writeError(w, http.StatusBadRequest, reasonInvalidArgument, "invalid pageToken")
		return
	}

	writeJSON(w, http.StatusOK, listTopicSnapshotsResponse{Snapshots: page.Items, NextPageToken: page.NextPageToken})
}

func writeSnapshot(w http.ResponseWriter, snap *mqdriver.PubSubSnapshot, err error) {
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, toSnapshot(snap))
}

func toSnapshot(snap *mqdriver.PubSubSnapshot) snapshot {
	return snapshot{
		Name:       snapshotName(snap.Project, snap.Name),
		Topic:      snap.Topic,
		ExpireTime: snap.ExpireTime.Format(time.RFC3339Nano),
		Labels:     snap.Labels,
	}
}
