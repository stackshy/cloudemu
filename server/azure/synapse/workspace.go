package synapse

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/synapse/driver"
)

func (h *Handler) serveWorkspace(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	switch r.Method {
	case http.MethodPut:
		h.putWorkspace(w, r, rp)
	case http.MethodPatch:
		h.patchWorkspace(w, r, rp)
	case http.MethodGet:
		ws, err := h.synapse.GetWorkspace(r.Context(), workspaceRef(rp))
		writeResource(w, http.StatusOK, ws, err, toWorkspaceResponse)
	case http.MethodDelete:
		existed, err := h.synapse.DeleteWorkspace(r.Context(), workspaceRef(rp))
		writeDeleted(w, existed, err)
	default:
		methodNotAllowed(w)
	}
}

// putWorkspace serves the create/replace LRO. The synchronous 201/200 body
// carries provisioningState=Succeeded and no async header, so the armsynapse
// BeginCreateOrUpdate poller finalizes on its first poll.
func (h *Handler) putWorkspace(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if rp.ResourceGroup == "" {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, "missing resourceGroups segment"))
		return
	}

	var req workspaceRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	ws, created, err := h.synapse.CreateOrUpdateWorkspace(r.Context(), workspaceRef(rp), req.input())

	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}

	writeResource(w, status, ws, err, toWorkspaceResponse)
}

// patchWorkspace serves the update LRO.
func (h *Handler) patchWorkspace(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var req workspaceRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	ws, err := h.synapse.UpdateWorkspace(r.Context(), workspaceRef(rp), req.input())
	writeResource(w, http.StatusOK, ws, err, toWorkspaceResponse)
}

// listWorkspaces serves both the by-resource-group and by-subscription pagers,
// distinguished by whether the path carries a resource group.
func (h *Handler) listWorkspaces(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if !onlyGet(w, r) {
		return
	}

	list, err := h.synapse.ListWorkspaces(r.Context(), rp.Subscription, rp.ResourceGroup)
	writeList(w, list, err, toWorkspaceResponse)
}

func (req *workspaceRequest) input() *driver.WorkspaceInput {
	return &driver.WorkspaceInput{
		Location:                 req.Location,
		Tags:                     req.Tags,
		Identity:                 req.Identity,
		DefaultDataLakeStorage:   (*driver.DataLakeStorage)(req.Properties.DefaultDataLakeStorage),
		SQLAdministratorLogin:    req.Properties.SQLAdministratorLogin,
		ManagedResourceGroupName: req.Properties.ManagedResourceGroupName,
		ManagedVirtualNetwork:    req.Properties.ManagedVirtualNetwork,
		PublicNetworkAccess:      req.Properties.PublicNetworkAccess,
	}
}

func toWorkspaceResponse(ws *driver.Workspace) workspaceResponse {
	return workspaceResponse{
		ID:       ws.ID,
		Name:     ws.Name,
		Type:     armTypeWorkspace,
		Location: ws.Location,
		Tags:     ws.Tags,
		Identity: ws.Identity,
		Properties: workspaceRespProps{
			ProvisioningState:        ws.ProvisioningState,
			DefaultDataLakeStorage:   (*dataLakeStorage)(ws.DefaultDataLakeStorage),
			SQLAdministratorLogin:    ws.SQLAdministratorLogin,
			ManagedResourceGroupName: ws.ManagedResourceGroupName,
			ManagedVirtualNetwork:    ws.ManagedVirtualNetwork,
			PublicNetworkAccess:      ws.PublicNetworkAccess,
			ConnectivityEndpoints:    ws.ConnectivityEndpoints,
			WorkspaceUID:             ws.WorkspaceUID,
		},
	}
}
