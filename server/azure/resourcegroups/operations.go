package resourcegroups

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// operation is the recorded outcome of an asynchronous resource-group
// operation: a delete, a move or a move validation. The work itself runs
// inside the request that starts it, so the Location poll only reports what
// already happened.
type operation struct {
	// status is the terminal status the poll answers when the operation
	// succeeded: 200 for a delete, 204 for a move and a move validation.
	status int
	// code and message describe a failure. An empty code means success.
	code    string
	message string
}

const (
	opIDBytes = 8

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

	h.ops[opKey(sub, id)] = op
}

func (h *Handler) lookupOp(sub, id string) (operation, bool) {
	h.opsMu.Lock()
	defer h.opsMu.Unlock()

	op, ok := h.ops[opKey(sub, id)]

	return op, ok
}

func newOpID() string {
	b := make([]byte, opIDBytes)
	_, _ = rand.Read(b)

	return hex.EncodeToString(b)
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
