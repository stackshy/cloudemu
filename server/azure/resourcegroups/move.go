package resourcegroups

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// moveRequest is the moveResources / validateMoveResources POST body: see
// https://learn.microsoft.com/rest/api/resources/resources/move-resources
// ("ResourcesMoveInfo").
type moveRequest struct {
	Resources           []string `json:"resources"`
	TargetResourceGroup string   `json:"targetResourceGroup"`
}

// serveMove answers moveResources (apply=true) and validateMoveResources
// (apply=false). A rejected request is answered at once with the error, so a
// client's poller never starts; an accepted one gets 202 and a Location the SDK
// polls, which reports success at once because the work already ran.
//
// This differs from Azure in one visible way: Azure accepts most requests with
// 202 and reports a provider validation failure on the poll, so an SDK caller
// sees it from PollUntilDone. Here every failure comes back from the Begin call
// itself.
func (h *Handler) serveMove(w http.ResponseWriter, r *http.Request, sub, name string, apply bool) {
	if r.Method != http.MethodPost {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "POST required"))
		return
	}

	var req moveRequest
	if !azurearm.DecodeJSONFor(w, r, &req, func() bool { return h.groupExists(w, r, sub, name) }) {
		return
	}

	if err := h.store.Move(r.Context(), sub, name, req.TargetResourceGroup, req.Resources, !apply); err != nil {
		WriteErr(w, err)
		return
	}

	azurearm.AcceptAsync(w, r)
	w.WriteHeader(http.StatusAccepted)
}

// groupExists answers r with 404 when the group is missing.
func (h *Handler) groupExists(w http.ResponseWriter, r *http.Request, sub, name string) bool {
	_, err := h.store.GetResourceGroup(r.Context(), sub, name)
	if err != nil {
		WriteErr(w, err)
	}

	return err == nil
}
