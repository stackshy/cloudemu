package aps

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/aps/driver"
)

func (h *Handler) createWorkspace(w http.ResponseWriter, r *http.Request) {
	raw, ok := decodeBodyMap(w, r)
	if !ok {
		return
	}

	// An absent alias means none, but an empty one breaks the 1-100 length
	// constraint. Only the wire format can tell the two apart.
	if v, present := raw["alias"]; present && string(v) == `""` {
		writeErr(w, &driver.APIError{
			Exception: driver.ExValidation,
			Err:       cerrors.New(cerrors.InvalidArgument, "alias must have length greater than or equal to 1"),
			Field:     "alias",
		})

		return
	}

	ws, err := h.aps.CreateWorkspace(r.Context(), &driver.CreateWorkspaceInput{
		Alias:       stringField(raw, "alias"),
		KmsKeyArn:   stringField(raw, "kmsKeyArn"),
		ClientToken: stringField(raw, "clientToken"),
		Tags:        tagsFromBody(raw),
	})
	if err != nil {
		writeErr(w, err)

		return
	}

	body := map[string]any{
		"arn":         ws.Arn,
		"workspaceId": ws.WorkspaceID,
		"status":      statusBlock(ws.Status),
	}
	if ws.KmsKeyArn != "" {
		body["kmsKeyArn"] = ws.KmsKeyArn
	}

	if ws.Tags != nil {
		body["tags"] = ws.Tags
	}

	writeJSON(w, http.StatusAccepted, body)
}

func (h *Handler) describeWorkspace(w http.ResponseWriter, r *http.Request, id string) {
	ws, err := h.aps.DescribeWorkspace(r.Context(), id)
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"workspace": workspaceToWire(ws)})
}

func (h *Handler) deleteWorkspace(w http.ResponseWriter, r *http.Request, id string) {
	if err := h.aps.DeleteWorkspace(r.Context(), id); err != nil {
		writeErr(w, err)

		return
	}

	w.WriteHeader(http.StatusAccepted)
}

func (h *Handler) listWorkspaces(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	page, ok := pageParam(w, q)
	if !ok {
		return
	}

	workspaces, next, err := h.aps.ListWorkspaces(r.Context(), q.Get("alias"), page)
	if err != nil {
		writeErr(w, err)

		return
	}

	summaries := make([]map[string]any, 0, len(workspaces))
	for i := range workspaces {
		summaries = append(summaries, workspaceSummaryToWire(&workspaces[i]))
	}

	body := map[string]any{"workspaces": summaries}
	if next != "" {
		body["nextToken"] = next
	}

	writeJSON(w, http.StatusOK, body)
}

// serveAlias handles POST /workspaces/{id}/alias (UpdateWorkspaceAlias).
func (h *Handler) serveAlias(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)

		return
	}

	raw, ok := decodeBodyMap(w, r)
	if !ok {
		return
	}

	if err := h.aps.UpdateWorkspaceAlias(r.Context(), id, stringField(raw, "alias")); err != nil {
		writeErr(w, err)

		return
	}

	w.WriteHeader(http.StatusNoContent)
}
