package pubsub

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/scope"
)

// ---------- Pull / Acknowledge / ModifyAckDeadline ----------

const (
	// invalidAckIDReason is the per-ackId ErrorInfo metadata value the client
	// libraries read on an exactly-once subscription.
	invalidAckIDReason = "PERMANENT_FAILURE_INVALID_ACK_ID"
	invalidAckIDMsg    = "Some acknowledgement ids in the request were invalid."
)

func (h *Handler) pull(w http.ResponseWriter, r *http.Request, name string) {
	var req pullRequest
	if !decodePost(w, r, &req) {
		return
	}

	msgs, err := h.ps.Pull(r.Context(), name, req.MaxMessages)
	if err != nil {
		writeErr(w, err)
		return
	}

	h.pruneFor(r, name)

	var out pullResponse
	for i := range msgs {
		out.ReceivedMessages = append(out.ReceivedMessages, receivedMessage{
			AckID: msgs[i].AckID, DeliveryAttempt: msgs[i].DeliveryAttempt, Message: buildPubsubMessage(&msgs[i].Message),
		})
	}

	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) acknowledge(w http.ResponseWriter, r *http.Request, name string) {
	var req acknowledgeRequest
	if !decodePost(w, r, &req) {
		return
	}

	invalid, err := h.ps.Acknowledge(r.Context(), name, req.AckIDs)
	h.writeAcked(w, r, name, invalid, err)
}

func (h *Handler) modifyAckDeadline(w http.ResponseWriter, r *http.Request, name string) {
	var req modifyAckDeadlineRequest
	if !decodePost(w, r, &req) {
		return
	}

	invalid, err := h.ps.ModifyAckDeadline(r.Context(), name, req.AckIDs, req.AckDeadlineSeconds)
	h.writeAcked(w, r, name, invalid, err)
}

func (h *Handler) writeAcked(w http.ResponseWriter, r *http.Request, name string, invalid []string, err error) {
	if err != nil {
		writeErr(w, err)
		return
	}

	h.pruneFor(r, name)

	if len(invalid) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{})
		return
	}

	reasons := make(map[string]string, len(invalid))
	for _, id := range invalid {
		reasons[id] = invalidAckIDReason
	}

	writeAckError(w, reasons)
}

// pruneFor trims the log a subscription of the request's project reads.
func (h *Handler) pruneFor(r *http.Request, name string) {
	project, topic, ok := h.ps.SubscriptionTopic(scope.ProjectOr(r.Context(), h.defaultProject), name)
	if ok {
		h.ps.PruneTopicLog(project, topic)
	}
}

func decodePost(w http.ResponseWriter, r *http.Request, v any) bool {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, reasonMethodNotAllowed, "method not allowed")
		return false
	}

	return decodeJSON(w, r, v)
}

// writeAckError answers the ack ids an exactly-once subscription refused, each
// with its reason.
func writeAckError(w http.ResponseWriter, reasons map[string]string) {
	writeError(w, http.StatusBadRequest, reasonInvalidArgument, invalidAckIDMsg, map[string]any{
		"@type":    "type.googleapis.com/google.rpc.ErrorInfo",
		"reason":   "EXACTLY_ONCE_ACKID_FAILURE",
		"domain":   "pubsub.googleapis.com",
		"metadata": reasons,
	})
}
