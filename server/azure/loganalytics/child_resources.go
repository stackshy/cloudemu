package loganalytics

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	logdriver "github.com/stackshy/cloudemu/v2/services/logging/driver"
)

// childRequest is the inbound CreateOrUpdate body for a workspace child.
type childRequest struct {
	Etag       string         `json:"etag,omitempty"`
	Properties map[string]any `json:"properties"`
}

// childJSON is the ARM child-resource envelope.
type childJSON struct {
	ID         string         `json:"id"`
	Name       string         `json:"name"`
	Type       string         `json:"type"`
	Etag       string         `json:"etag,omitempty"`
	Properties map[string]any `json:"properties,omitempty"`
}

// childListResult is the paged list envelope for a workspace child collection.
type childListResult struct {
	Value []childJSON `json:"value"`
}

// serveChild routes CRUD for a workspace child collection (savedSearches /
// tables / dataExports). A missing workspace name segment lists the collection.
func (h *Handler) serveChild(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if _, err := h.workspace(r.Context(), rp); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	if rp.SubResourceName == "" {
		if r.Method != http.MethodGet {
			writeMethodNotAllowed(w)
			return
		}

		h.listChildren(w, r, rp)

		return
	}

	switch r.Method {
	case http.MethodPut:
		h.putChild(w, r, rp)
	case http.MethodGet:
		h.getChild(w, r, rp)
	case http.MethodDelete:
		h.deleteChild(w, r, rp)
	default:
		writeMethodNotAllowed(w)
	}
}

func (h *Handler) putChild(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var req childRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	child := &logdriver.ChildResource{
		Kind: rp.SubResource, Name: rp.SubResourceName, Etag: req.Etag, Properties: req.Properties,
	}
	if rp.SubResource == subTables {
		child.Properties = withProvisioningState(child.Properties)
	}

	res, err := h.logs.PutWorkspaceChild(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName, child)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, h.childToJSON(rp, res))
}

func (h *Handler) getChild(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	res, err := h.logs.GetWorkspaceChild(r.Context(),
		rp.Subscription, rp.ResourceGroup, rp.ResourceName, rp.SubResource, rp.SubResourceName)
	if cerrors.IsNotFound(err) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonNotFound, rp.SubResource+" "+rp.SubResourceName+" not found"))
		return
	}

	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, h.childToJSON(rp, res))
}

// deleteChild removes a workspace child. The missing-resource status differs per
// child type, matching the Log Analytics REST reference exactly:
//   - tables:        204 No Content ("Resource does not exist")
//   - dataExports:   404 Not Found (documented response, which the SDK ignores)
//   - savedSearches: only 200 is documented; a miss falls through to a 404
//     ErrorResponse ("Other Status Codes")
func (h *Handler) deleteChild(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	existed, err := h.logs.DeleteWorkspaceChild(r.Context(),
		rp.Subscription, rp.ResourceGroup, rp.ResourceName, rp.SubResource, rp.SubResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	if existed {
		w.WriteHeader(http.StatusOK)
		return
	}

	if rp.SubResource == subTables {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	azurearm.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonNotFound, rp.SubResource+" "+rp.SubResourceName+" not found"))
}

func (h *Handler) listChildren(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	items, err := h.logs.ListWorkspaceChildren(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName, rp.SubResource)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := childListResult{Value: make([]childJSON, 0, len(items))}

	for i := range items {
		out.Value = append(out.Value, h.childToJSON(rp, &items[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

// childToJSON renders a stored child as its ARM envelope. The id nests the child
// under the workspace ARM id; the type is the parent/child dotted form real ARM
// returns.
func (*Handler) childToJSON(rp *azurearm.ResourcePath, res *logdriver.ChildResource) childJSON {
	wsID := azurearm.BuildResourceID(rp.Subscription, rp.ResourceGroup, providerName, typeWorkspaces, rp.ResourceName)

	return childJSON{
		ID:         wsID + "/" + rp.SubResource + "/" + res.Name,
		Name:       res.Name,
		Type:       providerName + "/" + typeWorkspaces + "/" + rp.SubResource,
		Etag:       res.Etag,
		Properties: res.Properties,
	}
}

// withProvisioningState ensures a table's echoed properties carry a terminal
// provisioningState so the TablesClient LRO poller completes on the first
// response.
func withProvisioningState(props map[string]any) map[string]any {
	if props == nil {
		props = map[string]any{}
	}

	if _, ok := props["provisioningState"]; !ok {
		props["provisioningState"] = provisioningSucceeded
	}

	return props
}
