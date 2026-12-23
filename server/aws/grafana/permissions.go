package grafana

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/grafana/driver"
)

// updatePermissionsRequest is the UpdatePermissions request body.
type updatePermissionsRequest struct {
	UpdateInstructionBatch []driver.UpdateInstruction `json:"updateInstructionBatch"`
}

type listPermissionsResponse struct {
	Permissions []driver.PermissionEntry `json:"permissions"`
	NextToken   string                   `json:"nextToken,omitempty"`
}

func (h *Handler) updatePermissions(w http.ResponseWriter, r *http.Request, segs []string) {
	var req updatePermissionsRequest
	if !decodeBody(w, r, &req) {
		return
	}

	if err := h.g.UpdatePermissions(r.Context(), segs[segWorkspace], req.UpdateInstructionBatch); err != nil {
		writeErr(w, err)

		return
	}

	// errors is a required member. The batch is applied as a whole here, so no
	// single instruction can fail.
	writeJSON(w, http.StatusOK, map[string]any{"errors": []any{}})
}

func (h *Handler) listPermissions(w http.ResponseWriter, r *http.Request, segs []string) {
	page, ok := pageParams(w, r)
	if !ok {
		return
	}

	q := r.URL.Query()

	entries, next, err := h.g.ListPermissions(r.Context(), &driver.ListPermissionsInput{
		WorkspaceID: segs[segWorkspace],
		UserType:    q.Get("userType"),
		UserID:      q.Get("userId"),
		GroupID:     q.Get("groupId"),
		Page:        page,
	})
	if err != nil {
		writeErr(w, err)

		return
	}

	if entries == nil {
		entries = []driver.PermissionEntry{}
	}

	writeJSON(w, http.StatusOK, listPermissionsResponse{Permissions: entries, NextToken: next})
}
