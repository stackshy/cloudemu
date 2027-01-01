package pubsub

import (
	"errors"
	"net/http"
	"time"
)

var errTwoSeekTargets = errors.New("only one of time and snapshot may be set")

// seekTargetDecoder reads the target of a seek request, a protobuf oneof: the
// request may carry only one of its fields.
type seekTargetDecoder seekRequest

func (d seekTargetDecoder) oneTarget() error {
	if d.Time != nil && d.Snapshot != nil {
		return errTwoSeekTargets
	}

	return nil
}

// seek moves a subscription's cursor to a snapshot or a timestamp.
func (h *Handler) seek(w http.ResponseWriter, r *http.Request, name string) {
	var req seekRequest
	if !decodePost(w, r, &req) {
		return
	}

	if err := seekTargetDecoder(req).oneTarget(); err != nil {
		writeError(w, http.StatusBadRequest, reasonInvalidArgument, err.Error())
		return
	}

	switch {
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
