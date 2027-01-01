package pubsub

import (
	"net/http"

	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// seek moves a subscription's cursor to a snapshot or a timestamp.
func (h *Handler) seek(w http.ResponseWriter, r *http.Request, name string) {
	var req seekRequest
	if !decodePost(w, r, &req) {
		return
	}

	writeEmpty(w, h.ps.Seek(r.Context(), name, mqdriver.PubSubSeekTarget{Time: req.Time, Snapshot: req.Snapshot}))
}
