package keyvault

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

const typeDeletedManagedHSMs = "deletedManagedHSMs"

// isDeletedHSMPath reports whether rp is the deleted Managed HSM surface: the
// subscription deletedManagedHSMs list or locations/{l}/deletedManagedHSMs[/{n}].
// `az keyvault list-deleted` reads it next to deletedVaults.
func isDeletedHSMPath(rp *azurearm.ResourcePath) bool {
	return rp.ResourceType == typeDeletedManagedHSMs ||
		(rp.ResourceType == resourceLocations && rp.SubResource == typeDeletedManagedHSMs)
}

// serveDeletedHSMs answers the deleted Managed HSM surface. Managed HSMs are
// not emulated, so none is ever soft-deleted: lists are empty and a named
// lookup is not found.
func (*VaultARMHandler) serveDeletedHSMs(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodGet {
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
		return
	}

	if rp.ResourceType == typeDeletedManagedHSMs || rp.SubResourceName == "" {
		azurearm.WriteJSON(w, http.StatusOK, deletedVaultListResult{Value: []deletedVaultJSON{}})
		return
	}

	azurearm.WriteError(w, http.StatusNotFound, "ResourceNotFound",
		"The Resource 'Microsoft.KeyVault/deletedManagedHSMs/"+rp.SubResourceName+"' was not found.")
}
