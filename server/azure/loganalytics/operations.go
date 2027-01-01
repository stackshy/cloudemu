package loganalytics

import (
	"context"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	logdriver "github.com/stackshy/cloudemu/v2/services/logging/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// updateWorkspace serves Workspaces.Update, a PATCH of an existing workspace.
func (h *Handler) updateWorkspace(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var req workspaceRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	ws, err := h.logs.UpdateWorkspace(r.Context(), req.config(rp))
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toWorkspaceJSON(ws))
}

// config turns the request body into the driver input for the workspace rp names.
func (req *workspaceRequest) config(rp *azurearm.ResourcePath) *logdriver.WorkspaceConfig {
	return &logdriver.WorkspaceConfig{
		LogGroupConfig: logdriver.LogGroupConfig{
			Name:          rp.ResourceName,
			RetentionDays: req.retentionDays(),
			Tags:          req.Tags,
			Scope:         scope.Scope{Subscription: rp.Subscription, ResourceGroup: rp.ResourceGroup},
		},
		Location: req.Location,
		SKU:      req.skuName(),
		Settings: req.settings(),
	}
}

// createOrUpdateWorkspace serves Workspaces.CreateOrUpdate: 201 for a new
// workspace, 200 for an update.
func (h *Handler) createOrUpdateWorkspace(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var req workspaceRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	ws, created, err := h.logs.CreateOrUpdateWorkspace(r.Context(), req.config(rp))
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}

	azurearm.WriteJSON(w, status, toWorkspaceJSON(ws))
}

func (h *Handler) getWorkspace(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	ws, err := h.workspace(r.Context(), rp)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toWorkspaceJSON(ws))
}

// deleteWorkspace removes the workspace. Workspaces.Delete is an LRO in the SDK;
// returning 200 with an empty body completes the poller on the first response. A
// missing workspace makes the ARM DELETE idempotent: 204 No Content ("Resource
// does not exist"), not a 404 error body.
func (h *Handler) deleteWorkspace(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if err := h.logs.DeleteWorkspace(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName); err != nil {
		if cerrors.IsNotFound(err) {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		azurearm.WriteCErr(w, err)

		return
	}

	w.WriteHeader(http.StatusOK)
}

func (h *Handler) listWorkspaces(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	items, err := h.logs.ListWorkspaces(r.Context(),
		scope.Scope{Subscription: rp.Subscription, ResourceGroup: rp.ResourceGroup})
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := make([]workspaceJSON, 0, len(items))
	for i := range items {
		out = append(out, toWorkspaceJSON(&items[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, workspaceListResult{Value: out})
}

// workspace returns the workspace the request path names.
func (h *Handler) workspace(ctx context.Context, rp *azurearm.ResourcePath) (*logdriver.Workspace, error) {
	return h.logs.GetWorkspace(ctx, rp.Subscription, rp.ResourceGroup, rp.ResourceName)
}
