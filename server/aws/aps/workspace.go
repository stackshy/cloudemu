package aps

import (
	"encoding/json"
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/aps/driver"
)

func (h *Handler) createWorkspace(w http.ResponseWriter, r *http.Request) {
	raw := map[string]json.RawMessage{}

	ctx, ok := decodeBody(w, r, &raw)
	if !ok {
		return
	}

	alias, aliasSet := raw["alias"]

	ws, err := h.aps.CreateWorkspace(ctx, &driver.CreateWorkspaceInput{
		Alias:       stringField(raw, "alias"),
		AliasSet:    aliasSet && string(alias) != "null",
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

	writeJSON(w, http.StatusOK, map[string]any{fieldWorkspace: workspaceToWire(ws)})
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

	page, ok := decodePage(w, q)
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

	raw := map[string]json.RawMessage{}

	ctx, ok := decodeBody(w, r, &raw)
	if !ok {
		return
	}

	if err := h.aps.UpdateWorkspaceAlias(ctx, id, stringField(raw, "alias")); err != nil {
		writeErr(w, err)

		return
	}

	w.WriteHeader(http.StatusNoContent)
}
