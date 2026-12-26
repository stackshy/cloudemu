package resourcegroups

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// remove deletes a resource group. The store deletes what is in it.
func (h *Handler) remove(w http.ResponseWriter, r *http.Request, sub, name string) {
	// Real ARM answers a delete of a group that does not exist with 404
	// ResourceGroupNotFound (az group delete fails with it); the SDK delete
	// poller surfaces that as an error. Otherwise the answer is 202, and the
	// poll reports whether the resources in the group could be deleted.
	if _, err := h.store.DeleteResourceGroup(r.Context(), sub, name); err != nil {
		WriteErr(w, err)
		return
	}

	azurearm.AcceptAsync(w, r)
	w.WriteHeader(http.StatusAccepted)
}
