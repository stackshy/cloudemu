package aps

import (
	"encoding/json"
	"net/http"
)

// serveAlertManager routes /workspaces/{id}/alertmanager/definition.
func (h *Handler) serveAlertManager(w http.ResponseWriter, r *http.Request, workspaceID string) {
	switch r.Method {
	case http.MethodPost:
		h.createAlertManagerDefinition(w, r, workspaceID)
	case http.MethodPut:
		h.putAlertManagerDefinition(w, r, workspaceID)
	case http.MethodGet:
		h.describeAlertManagerDefinition(w, r, workspaceID)
	case http.MethodDelete:
		h.deleteAlertManagerDefinition(w, r, workspaceID)
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) createAlertManagerDefinition(w http.ResponseWriter, r *http.Request, workspaceID string) {
	raw := map[string]json.RawMessage{}

	ctx, ok := decodeBody(w, r, &raw)
	if !ok {
		return
	}

	def, err := h.aps.CreateAlertManagerDefinition(ctx, workspaceID, stringField(raw, "data"))
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, http.StatusAccepted, statusOnly(def.Status))
}

func (h *Handler) putAlertManagerDefinition(w http.ResponseWriter, r *http.Request, workspaceID string) {
	raw := map[string]json.RawMessage{}

	ctx, ok := decodeBody(w, r, &raw)
	if !ok {
		return
	}

	def, err := h.aps.PutAlertManagerDefinition(ctx, workspaceID, stringField(raw, "data"))
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, http.StatusAccepted, statusOnly(def.Status))
}

func (h *Handler) describeAlertManagerDefinition(w http.ResponseWriter, r *http.Request, workspaceID string) {
	def, err := h.aps.DescribeAlertManagerDefinition(r.Context(), workspaceID)
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"alertManagerDefinition": alertManagerToWire(def)})
}

func (h *Handler) deleteAlertManagerDefinition(w http.ResponseWriter, r *http.Request, workspaceID string) {
	if err := h.aps.DeleteAlertManagerDefinition(r.Context(), workspaceID); err != nil {
		writeErr(w, err)

		return
	}

	w.WriteHeader(http.StatusAccepted)
}
