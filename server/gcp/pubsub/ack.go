package pubsub

import (
	"net/http"
	"sort"
	"time"
)

// ---------- Acknowledge / ModifyAckDeadline ----------

const (
	// invalidAckIDReason is the per-ackId ErrorInfo metadata value the client
	// libraries read on an exactly-once subscription.
	invalidAckIDReason = "PERMANENT_FAILURE_INVALID_ACK_ID"
	invalidAckIDMsg    = "Some acknowledgement ids in the request were invalid."
)

func (h *Handler) acknowledge(w http.ResponseWriter, r *http.Request, name string) {
	var req acknowledgeRequest
	if !decodeAckRequest(w, r, &req) {
		return
	}

	if len(req.AckIDs) == 0 {
		writeError(w, http.StatusBadRequest, reasonInvalidArgument, "ackIds must not be empty")
		return
	}

	h.withLeases(w, r, name, req.AckIDs, func(sub *subState, id string, l *lease) {
		sub.acked[l.msgIdx] = true
		delete(sub.deliveryAttempts, l.msgIdx)
		delete(sub.notBefore, l.msgIdx)
		delete(sub.outstanding, id)
	})
}

func (h *Handler) modifyAckDeadline(w http.ResponseWriter, r *http.Request, name string) {
	var req modifyAckDeadlineRequest
	if !decodeAckRequest(w, r, &req) {
		return
	}

	if len(req.AckIDs) == 0 {
		writeError(w, http.StatusBadRequest, reasonInvalidArgument, "ackIds must not be empty")
		return
	}

	if req.AckDeadlineSeconds < 0 || req.AckDeadlineSeconds > maxAckDeadlineSeconds {
		writeError(w, http.StatusBadRequest, reasonInvalidArgument, "ackDeadlineSeconds must be between 0 and 600")
		return
	}

	h.withLeases(w, r, name, req.AckIDs, func(sub *subState, id string, l *lease) {
		now := h.now()

		// ackDeadlineSeconds == 0 nacks the message: it is redelivered at once,
		// or after the retry policy backoff.
		if req.AckDeadlineSeconds == 0 {
			delete(sub.outstanding, id)
			h.deliveryFailed(sub, l.msgIdx, now)

			return
		}

		l.deadline = now.Add(time.Duration(req.AckDeadlineSeconds) * time.Second)
	})
}

func decodeAckRequest(w http.ResponseWriter, r *http.Request, v any) bool {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, reasonMethodNotAllowed, "method not allowed")
		return false
	}

	return decodeJSON(w, r, v)
}

// withLeases applies fn to every live lease named by ackIDs. On an exactly-once
// subscription an unknown or expired ackId fails the request (the valid ones
// still apply); otherwise it is ignored.
func (h *Handler) withLeases(
	w http.ResponseWriter, r *http.Request, name string, ackIDs []string, fn func(*subState, string, *lease),
) {
	h.mu.Lock()

	sub, ok := h.subs[h.key(r, name)]
	if !ok {
		h.mu.Unlock()
		writeError(w, http.StatusNotFound, reasonNotFound, "subscription "+name+" not found")

		return
	}

	invalid := map[string]string{}
	now := h.now()

	for _, id := range ackIDs {
		l, has := sub.outstanding[id]
		if !has || (sub.cfg.EnableExactlyOnceDelivery && now.After(l.deadline)) {
			invalid[id] = invalidAckIDReason
			continue
		}

		fn(sub, id, l)
	}

	exactlyOnce := sub.cfg.EnableExactlyOnceDelivery
	h.pruneLocked(sub.topic)
	h.mu.Unlock()

	h.flushDeadLetters(r.Context())

	if exactlyOnce && len(invalid) > 0 {
		writeAckError(w, invalid)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{})
}

func writeAckError(w http.ResponseWriter, invalid map[string]string) {
	ids := make([]string, 0, len(invalid))
	for id := range invalid {
		ids = append(ids, id)
	}

	sort.Strings(ids)

	writeError(w, http.StatusBadRequest, reasonInvalidArgument, invalidAckIDMsg, map[string]any{
		"@type":    "type.googleapis.com/google.rpc.ErrorInfo",
		"reason":   "EXACTLY_ONCE_ACKID_FAILURE",
		"domain":   "pubsub.googleapis.com",
		"metadata": invalid,
	})
}
