package grafana

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/grafana/driver"
)

func (h *Handler) createWorkspace(w http.ResponseWriter, r *http.Request, _ []string) {
	var in driver.CreateWorkspaceInput
	if !decodeBody(w, r, &in) {
		return
	}

	out, err := h.g.CreateWorkspace(r.Context(), &in)
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, http.StatusAccepted, workspaceResponse(out))
}

func (h *Handler) describeWorkspace(w http.ResponseWriter, r *http.Request, segs []string) {
	out, err := h.g.DescribeWorkspace(r.Context(), segs[segWorkspace])
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, http.StatusOK, workspaceResponse(out))
}

func (h *Handler) updateWorkspace(w http.ResponseWriter, r *http.Request, segs []string) {
	var in driver.UpdateWorkspaceInput
	if !decodeBody(w, r, &in) {
		return
	}

	in.ID = segs[segWorkspace]

	out, err := h.g.UpdateWorkspace(r.Context(), &in)
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, http.StatusAccepted, workspaceResponse(out))
}

func (h *Handler) deleteWorkspace(w http.ResponseWriter, r *http.Request, segs []string) {
	out, err := h.g.DeleteWorkspace(r.Context(), segs[segWorkspace])
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, http.StatusAccepted, workspaceResponse(out))
}

func (h *Handler) listWorkspaces(w http.ResponseWriter, r *http.Request, _ []string) {
	page, ok := pageParams(w, r)
	if !ok {
		return
	}

	items, next, err := h.g.ListWorkspaces(r.Context(), page)
	if err != nil {
		writeErr(w, err)

		return
	}

	summaries := make([]map[string]any, 0, len(items))
	for i := range items {
		summaries = append(summaries, workspaceSummaryToWire(&items[i]))
	}

	body := map[string]any{"workspaces": summaries}
	if next != "" {
		body["nextToken"] = next
	}

	writeJSON(w, http.StatusOK, body)
}
