package aps

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/aps/driver"
)

// servePolicy routes /workspaces/{id}/policy.
func (h *Handler) servePolicy(w http.ResponseWriter, r *http.Request, workspaceID string) {
	switch r.Method {
	case http.MethodPut:
		h.putResourcePolicy(w, r, workspaceID)
	case http.MethodGet:
		h.describeResourcePolicy(w, r, workspaceID)
	case http.MethodDelete:
		h.deleteResourcePolicy(w, r, workspaceID)
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) putResourcePolicy(w http.ResponseWriter, r *http.Request, workspaceID string) {
	var req putPolicyRequest

	ctx, ok := decodeBody(w, r, &req)
	if !ok {
		return
	}

	p, err := h.aps.PutResourcePolicy(ctx, &driver.PutResourcePolicyInput{
		WorkspaceID: workspaceID,
		Document:    req.PolicyDocument,
		RevisionID:  req.RevisionID,
		ClientToken: req.ClientToken,
	})
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, http.StatusAccepted, policyJSON{PolicyStatus: p.Status, RevisionID: p.RevisionID})
}

func (h *Handler) describeResourcePolicy(w http.ResponseWriter, r *http.Request, workspaceID string) {
	p, err := h.aps.DescribeResourcePolicy(r.Context(), workspaceID)
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, http.StatusOK, policyJSON{PolicyDocument: p.Document, PolicyStatus: p.Status, RevisionID: p.RevisionID})
}

func (h *Handler) deleteResourcePolicy(w http.ResponseWriter, r *http.Request, workspaceID string) {
	if err := h.aps.DeleteResourcePolicy(r.Context(), workspaceID, r.URL.Query().Get("revisionId")); err != nil {
		writeErr(w, err)

		return
	}

	w.WriteHeader(http.StatusAccepted)
}
