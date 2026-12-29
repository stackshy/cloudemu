package iam

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// Deny assignments are created only by Azure itself (Blueprints, Managed
// Applications, system-protected assignments); no customer API writes them.
const denyAssignmentsSuffix = "denyassignments"

// denyAssignmentList is the ARM list envelope of deny assignments.
type denyAssignmentList struct {
	Value []struct{} `json:"value"`
}

// serveDenyAssignments answers GET (Get or List). Other verbs are rejected:
// deny assignments are read-only over the wire.
func (h *Handler) serveDenyAssignments(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet {
		writeCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed,
			"denyAssignments is a read-only surface: "+r.Method+" is not supported"))
		return
	}

	if id == "" {
		items, err := h.iam.ListDenyAssignments(r.Context())
		if err != nil {
			writeCErr(w, err)
			return
		}

		writeARMJSON(w, http.StatusOK, denyAssignmentList{Value: make([]struct{}, len(items))})

		return
	}

	if _, err := h.iam.GetDenyAssignment(r.Context(), id); err != nil {
		writeCErr(w, err)
		return
	}

	writeARMJSON(w, http.StatusOK, struct{}{})
}
