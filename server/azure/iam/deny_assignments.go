package iam

import "net/http"

// Deny assignments are created only by Azure itself (Blueprints, Managed
// Applications, system-protected assignments); no customer API writes them.
// No wire path creates one here, so List is always empty and Get is always
// 404, with no store behind either: what a subscription that never had
// Blueprints or Managed Applications returns.
const denyAssignmentsSuffix = "denyassignments"

// denyAssignmentList is the ARM list envelope of deny assignments.
type denyAssignmentList struct {
	Value []struct{} `json:"value"`
}

// serveDenyAssignments answers GET (Get or List). Other verbs are rejected:
// deny assignments are read-only over the wire.
func serveDenyAssignments(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet {
		writeARMError(w, http.StatusMethodNotAllowed, "MethodNotAllowed",
			"denyAssignments is a read-only surface: "+r.Method+" is not supported")
		return
	}

	if id == "" {
		writeARMJSON(w, http.StatusOK, denyAssignmentList{Value: []struct{}{}})
		return
	}

	writeARMError(w, http.StatusNotFound, "DenyAssignmentNotFound",
		"deny assignment "+id+" not found")
}
