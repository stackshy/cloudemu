package virtualmachines

import (
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// Shared wire bits of the host group, capacity reservation and gallery
// handlers.
const (
	expandParam              = "$expand"
	expandInstanceView       = "instanceView"
	codeLocationRequired     = "LocationRequired"
	msgLocationRequired      = "The location property is required for this definition."
	codeCannotDeleteResource = "CannotDeleteResource"
)

// putStatus is the PUT reply status: 201 for a create, 200 for a replace.
func putStatus(created bool) int {
	if created {
		return http.StatusCreated
	}

	return http.StatusOK
}

// writePutErr answers a failed child PUT. The provider's only NotFound on a
// put is a missing parent, which ARM reports as ParentResourceNotFound.
func writePutErr(w http.ResponseWriter, err error) {
	if cerrors.IsNotFound(err) {
		azurearm.WriteParentNotFound(w, err)
		return
	}

	azurearm.WriteCErr(w, err)
}

// writeDeleteResult answers a delete: 200 when it removed the resource, 204
// when there was nothing to remove (ARM deletes are idempotent), and 409 with
// conflictCode when the resource still has children.
func writeDeleteResult(w http.ResponseWriter, err error, conflictCode string) {
	switch {
	case err == nil:
		w.WriteHeader(http.StatusOK)
	case cerrors.IsNotFound(err):
		w.WriteHeader(http.StatusNoContent)
	case cerrors.IsFailedPrecondition(err):
		azurearm.WriteError(w, http.StatusConflict, conflictCode, cerrors.Message(err))
	default:
		azurearm.WriteCErr(w, err)
	}
}

// writeAsyncPut answers a long-running PUT or PATCH the way ARM does: the
// resource body with an Azure-AsyncOperation header the client polls to
// completion.
func writeAsyncPut(w http.ResponseWriter, r *http.Request, status int, body any) {
	azurearm.AcceptAsync(w, r)
	w.Header().Del("Retry-After") // sent only with a 202
	azurearm.WriteJSON(w, status, body)
}

// writeAsyncDelete answers a long-running delete: 202 with an operation to
// poll when it removed the resource, otherwise as writeDeleteResult.
func writeAsyncDelete(w http.ResponseWriter, r *http.Request, err error, conflictCode string) {
	if err == nil {
		writeAcceptedAsync(w, r)
		return
	}

	writeDeleteResult(w, err, conflictCode)
}

// subResourceIDs renders ids as ARM {"id": ...} references; never nil, so an
// empty list serializes as [].
func subResourceIDs(ids []string) []subResource {
	out := make([]subResource, 0, len(ids))
	for _, id := range ids {
		out = append(out, subResource{ID: id})
	}

	return out
}

// childID is the ARM id of a nested resource: the parent's id followed by
// each {type}/{name} pair in segs.
func childID(subscription, resourceGroup, parentType, parentName string, segs ...string) string {
	id := azurearm.BuildResourceID(subscription, resourceGroup, providerName, parentType, parentName)
	for _, s := range segs {
		id += "/" + s
	}

	return id
}

// writeVMPutErr answers a failed VM create or update. A network interface
// already attached to another VM is ARM's 400 NicInUse; anything else maps by
// its canonical code.
func writeVMPutErr(w http.ResponseWriter, subscription string, err error) {
	var inUse *netdriver.AzureNICInUseError
	if errors.As(err, &inUse) {
		nicID := azurearm.BuildResourceID(subscription, inUse.ResourceGroup, "Microsoft.Network", "networkInterfaces", inUse.Name)
		azurearm.WriteError(w, http.StatusBadRequest, "NicInUse", "Network Interface "+nicID+
			" is used by existing resource "+inUse.VMID+". In order to delete the network interface, it must be"+
			" dissociated from the resource. To learn more, see aka.ms/deletenic.")

		return
	}

	azurearm.WriteCErr(w, err)
}

// writeAcceptedAsync answers 202 with the poll URLs of the operation the
// driver call started.
func writeAcceptedAsync(w http.ResponseWriter, r *http.Request) {
	azurearm.AcceptAsync(w, r)
	w.WriteHeader(http.StatusAccepted)
}
