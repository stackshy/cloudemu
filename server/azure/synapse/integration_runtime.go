package synapse

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/synapse/driver"
)

func (h *Handler) serveIntRuntime(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	switch {
	case rp.SubResourceName == "":
		if onlyGet(w, r) {
			list, err := h.synapse.ListIntegrationRuntimes(r.Context(), workspaceRef(rp))
			writeList(w, list, err, toIntRuntimeResponse)
		}
	case rp.SubResourceAction != "":
		h.intRuntimeAction(w, r, rp)
	default:
		serveChildItem(w, r, rp, h.putIntRuntime, h.synapse.GetIntegrationRuntime, h.synapse.DeleteIntegrationRuntime,
			toIntRuntimeResponse)
	}
}

// putIntRuntime serves the create/update LRO. The armsynapse
// IntegrationRuntimesClient.BeginCreate poller accepts a synchronous 200 (or
// 202), not 201.
func (h *Handler) putIntRuntime(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var req integrationRuntimeRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	ir, err := h.synapse.CreateOrUpdateIntegrationRuntime(r.Context(), workspaceRef(rp), rp.SubResourceName, req.Properties)
	writeResource(w, http.StatusOK, ir, err, toIntRuntimeResponse)
}

// intRuntimeAction serves start and stop. The synchronous 200 makes the
// armsynapse BeginStart/BeginStop poller finalize on its first poll.
func (h *Handler) intRuntimeAction(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}

	switch strings.ToLower(rp.SubResourceAction) {
	case actionStart:
		status, err := h.synapse.StartIntegrationRuntime(r.Context(), workspaceRef(rp), rp.SubResourceName)
		writeResource(w, http.StatusOK, status, err, toIntRuntimeStatusResponse)
	case actionStop:
		// Azure answers a stop with no body.
		err := h.synapse.StopIntegrationRuntime(r.Context(), workspaceRef(rp), rp.SubResourceName)
		writeDeleted(w, true, err)
	default:
		azurearm.WriteCErr(w, cerrors.New(cerrors.NotFound, "unsupported integration runtime action"))
	}
}

func toIntRuntimeStatusResponse(s *driver.IntegrationRuntimeStatus) integrationRuntimeStatusResponse {
	return integrationRuntimeStatusResponse{
		Name:       s.Name,
		Properties: integrationRuntimeStatusProps{Type: s.Type, State: s.State, DataFactoryName: s.WorkspaceName},
	}
}

func toIntRuntimeResponse(ir *driver.IntegrationRuntime) integrationRuntimeResponse {
	return integrationRuntimeResponse{
		ID:         ir.ID,
		Name:       ir.Name,
		Type:       armTypeIntRuntime,
		Etag:       azurearm.ETag(ir.ID),
		Properties: ir.Properties,
	}
}
