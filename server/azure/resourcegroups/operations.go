package resourcegroups

import (
	"encoding/json"
	"fmt"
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
// A failed operation answers 409 with its error, like ARM. An id with no record
// (never issued, pruned, or lost) answers 404 rather than claiming a success the
// handler cannot vouch for; recorded outcomes persist with the handler state.
func (h *Handler) pollOperation(w http.ResponseWriter, sub, id string) {
	op, ok := h.lookupOp(sub, id)
	if !ok {
		azurearm.WriteError(w, http.StatusNotFound, "NotFound", "The operation '"+id+"' could not be found.")
		return
	}

	if op.code != "" {
		azurearm.WriteError(w, http.StatusConflict, op.code, op.message)
		return
	}

	w.WriteHeader(op.status)
}

// persistedOp is one recorded operation in a snapshot.
type persistedOp struct {
	Key     string    `json:"key"`
	Status  int       `json:"status"`
	Code    string    `json:"code,omitempty"`
	Message string    `json:"message,omitempty"`
	At      time.Time `json:"at"`
}

// ExportState captures the recorded delete outcomes for a snapshot.
func (h *Handler) ExportState(_ bool) (json.RawMessage, error) {
	h.opsMu.Lock()
	defer h.opsMu.Unlock()

	out := make([]persistedOp, 0, len(h.ops))
	for k, op := range h.ops {
		out = append(out, persistedOp{Key: k, Status: op.status, Code: op.code, Message: op.message, At: op.at})
	}

	raw, err := json.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("resourcegroups: export operations: %w", err)
	}

	return raw, nil
}

// ImportState replaces the recorded outcomes with the exported set.
func (h *Handler) ImportState(raw json.RawMessage) error {
	var in []persistedOp
	if err := json.Unmarshal(raw, &in); err != nil {
		return fmt.Errorf("resourcegroups: import operations: %w", err)
	}

	h.opsMu.Lock()
	defer h.opsMu.Unlock()

	h.ops = make(map[string]operation, len(in))
	for _, p := range in {
		h.ops[p.Key] = operation{status: p.Status, code: p.Code, message: p.Message, at: p.At}
	}

	h.pruneOpsLocked(h.clock.Now())

	return nil
}
