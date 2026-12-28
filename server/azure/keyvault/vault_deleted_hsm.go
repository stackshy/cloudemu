package keyvault

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

const typeDeletedManagedHSMs = "deletedManagedHSMs"

// isDeletedHSMPath reports whether rp is on the deleted Managed HSM surface:
// the subscription deletedManagedHSMs list or locations/{l}/deletedManagedHSMs/{n}.
// `az keyvault list-deleted` reads the list next to deletedVaults.
func isDeletedHSMPath(rp *azurearm.ResourcePath) bool {
	return rp.ResourceType == typeDeletedManagedHSMs ||
		(rp.ResourceType == resourceLocations && rp.SubResource == typeDeletedManagedHSMs)
}

// serveDeletedHSMs answers the deleted Managed HSM surface. Managed HSMs are
// not emulated, so none is ever soft-deleted: the subscription list is empty
// and every other shape is not found (the API has no location-level list).
func (*VaultARMHandler) serveDeletedHSMs(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodGet {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	if rp.ResourceType == typeDeletedManagedHSMs && rp.ResourceName == "" {
		azurearm.WriteJSON(w, http.StatusOK, deletedVaultListResult{Value: []deletedVaultJSON{}})
		return
	}

	name := rp.SubResourceName
	if rp.ResourceType == typeDeletedManagedHSMs {
		name = rp.ResourceName
	}

	if name == "" {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonInvalidResourceType,
			"The resource type 'locations/deletedManagedHSMs' could not be listed at this scope."))

		return
	}

	azurearm.WriteCErr(w, cerrors.New(cerrors.NotFound, "The Resource 'Microsoft.KeyVault/deletedManagedHSMs/"+name+"' was not found."))
}
