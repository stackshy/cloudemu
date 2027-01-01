package pubsub

import (
	"net/http"
	"time"
)

// seek moves a subscription's cursor to a snapshot or a timestamp.
func (h *Handler) seek(w http.ResponseWriter, r *http.Request, name string) {
	var req seekRequest
	if !decodePost(w, r, &req) {
		return
	}

	switch {
	case req.Snapshot != nil && req.Time != nil:
		writeError(w, http.StatusBadRequest, reasonInvalidArgument, "only one of time and snapshot may be set")
	case req.Snapshot != nil && *req.Snapshot != "":
		writeEmpty(w, h.ps.SeekToSnapshot(r.Context(), name, *req.Snapshot))
	case req.Time != nil && *req.Time != "":
		t, err := time.Parse(time.RFC3339Nano, *req.Time)
		if err != nil {
			writeError(w, http.StatusBadRequest, reasonInvalidArgument, "invalid time: "+err.Error())
			return
		}

		writeEmpty(w, h.ps.SeekToTime(r.Context(), name, t))
	default:
		writeError(w, http.StatusBadRequest, reasonInvalidArgument, "seek requires time or snapshot")
	}
}
