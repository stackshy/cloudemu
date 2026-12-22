package resourcegroups

import (
	"net/http"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// operation is the recorded outcome of an asynchronous resource-group
// operation: a delete. The work itself runs
// inside the request that starts it, so the Location poll only reports what
// already happened.
type operation struct {
	// status is the terminal status the poll answers when the operation
	// succeeded: 200 for a delete.
	status int
	// code and message describe a failure. An empty code means success.
	code    string
	message string
	// at is when the operation was recorded, for pruning.
	at time.Time
}

const (
	// maxOps and opMaxAge bound the record: operations older than opMaxAge are
	// dropped, and past maxOps entries the oldest go first.
	maxOps   = 10000
	opMaxAge = time.Hour

	// codeDeletionBlocked is the code ARM reports when part of a resource group
	// could not be deleted.
	codeDeletionBlocked = "ResourceGroupDeletionBlocked"
)

func opKey(sub, id string) string {
	return strings.ToLower(sub + "/" + id)
}

func (h *Handler) recordOp(sub, id string, op operation) {
	h.opsMu.Lock()
	defer h.opsMu.Unlock()

	op.at = h.clock.Now()
	h.ops[opKey(sub, id)] = op
	h.pruneOpsLocked(op.at)
}

// pruneOpsLocked drops expired operations, then the oldest ones beyond maxOps.
func (h *Handler) pruneOpsLocked(now time.Time) {
	for k, op := range h.ops {
		if now.Sub(op.at) > opMaxAge {
			delete(h.ops, k)
		}
	}

	for len(h.ops) > maxOps {
		oldest, first := "", true

		for k, op := range h.ops {
			if first || op.at.Before(h.ops[oldest].at) {
				oldest, first = k, false
			}
		}

		delete(h.ops, oldest)
	}
}

func (h *Handler) lookupOp(sub, id string) (operation, bool) {
	h.opsMu.Lock()
	defer h.opsMu.Unlock()

	op, ok := h.ops[opKey(sub, id)]

	return op, ok
}

// pollOperation answers a GET of /subscriptions/{sub}/operationresults/{id}.
// A failed operation answers 409 with its error, like ARM. An id the handler
// never issued keeps answering 200, which is what an SDK poller of a delete
// started before the handler restarted expects.
func (h *Handler) pollOperation(w http.ResponseWriter, sub, id string) {
	op, ok := h.lookupOp(sub, id)
	if !ok {
		w.WriteHeader(http.StatusOK)
		return
	}

	if op.code != "" {
		azurearm.WriteError(w, http.StatusConflict, op.code, op.message)
		return
	}

	w.WriteHeader(op.status)
}
