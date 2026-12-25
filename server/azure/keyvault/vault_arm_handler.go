// This file implements the Key Vault control-plane (ARM) resource
// Microsoft.KeyVault/vaults as a server.Handler. Real
// github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/keyvault/armkeyvault
// Vaults clients configured with a custom endpoint hit this handler the same
// way they hit management.azure.com, driving the KeyVaultVaults control plane
// (CreateOrUpdate/Get/List/Delete).
//
// It is disjoint from the Key Vault data-plane surfaces (/secrets, /keys,
// /certificates) served by the other handlers in this package: those manage the
// objects inside a vault, whereas this manages the vault resource itself.
//
// Coverage:
//
//	PUT    .../providers/Microsoft.KeyVault/vaults/{name}   : Vaults.BeginCreateOrUpdate (LRO, completes inline)
//	GET    .../providers/Microsoft.KeyVault/vaults/{name}   : Vaults.Get
//	PATCH  .../providers/Microsoft.KeyVault/vaults/{name}   : Vaults.Update (partial merge, not a full replace)
//	DELETE .../providers/Microsoft.KeyVault/vaults/{name}   : Vaults.Delete
//	GET    .../providers/Microsoft.KeyVault/locations/{l}/deletedVaults/{n}       : Vaults.GetDeleted
//	POST   .../subscriptions/{sub}/providers/Microsoft.KeyVault/checkNameAvailability : Vaults.CheckNameAvailability
//	POST   .../subscriptions/{sub}/providers/Microsoft.KeyVault/checkMhsmNameAvailability : same, for Managed HSM names
//	GET    .../providers/Microsoft.KeyVault/deletedVaults                         : Vaults.ListDeleted
//	GET    .../providers/Microsoft.KeyVault/deletedManagedHSMs                    : always empty (no Managed HSM)
//	POST   .../providers/Microsoft.KeyVault/locations/{l}/deletedVaults/{n}/purge : Vaults.BeginPurgeDeleted
//	GET    .../resourceGroups/{rg}/providers/Microsoft.KeyVault/vaults : Vaults.ListByResourceGroup
//	GET    .../subscriptions/{sub}/providers/Microsoft.KeyVault/vaults  : Vaults.ListBySubscription
package keyvault

import (
	"context"
	"net/http"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	secretsdriver "github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// VaultARMHandler serves Microsoft.KeyVault/vaults ARM requests against a
// KeyVaultVaults control-plane backend.
type VaultARMHandler struct {
	vaults secretsdriver.KeyVaultVaults
}

// NewVaultARM returns a Key Vault ARM (control-plane) handler backed by v.
func NewVaultARM(v secretsdriver.KeyVaultVaults) *VaultARMHandler {
	return &VaultARMHandler{vaults: v}
}

// PurgeResourceGroup deletes every vault in the resource group, with its access
// policies, secrets, keys and certificates, backing the resource-group cascade.
func (h *VaultARMHandler) PurgeResourceGroup(ctx context.Context, subscription, resourceGroup string) error {
	return azurearm.PurgeVia(ctx, h.vaults, subscription, resourceGroup)
}

// Matches reports whether the handler serves r.
func (h *VaultARMHandler) Matches(r *http.Request) bool {
	return h.claims(r)
}

// claims accepts ARM URLs targeting Microsoft.KeyVault/vaults. The provider name
// is unique among Azure handlers, so registration order is unconstrained; it
// registers before the permissive BlobStorage fallback.
func (*VaultARMHandler) claims(r *http.Request) bool {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		return false
	}

	return rp.Provider == vaultProviderName && (rp.ResourceType == vaultResourceType || isDeletedVaultsPath(&rp) ||
		isDeletedHSMPath(&rp) || isNameCheckPath(&rp))
}

// Routes declares the ARM resource types the handler serves.
func (h *VaultARMHandler) Routes() []server.Route {
	return server.ARMRoutes(vaultProviderName, h.claims,
		vaultResourceType,
		typeDeletedVaults,
		typeDeletedManagedHSMs,
		resourceLocations,
		checkNameAvailabilityType,
		checkMhsmNameType,
	)
}

// ServeHTTP routes on the parsed path shape and method.
func (h *VaultARMHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		azurearm.WriteError(w, http.StatusBadRequest, "InvalidPath", "malformed ARM path")
		return
	}

	if h.serveSubscriptionLevel(w, r, &rp) {
		return
	}

	// Collection list: no vault name (subscription- or RG-scoped list).
	if rp.ResourceName == "" {
		if r.Method != http.MethodGet {
			azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
			return
		}

		h.listVaults(w, r, &rp)

		return
	}

	if h.serveVaultChild(w, r, &rp) {
		return
	}

	switch r.Method {
	case http.MethodPut:
		h.createOrUpdateVault(w, r, &rp)
	case http.MethodGet:
		h.getVault(w, r, &rp)
	case http.MethodDelete:
		h.deleteVault(w, r, &rp)
	case http.MethodPatch:
		h.updateVault(w, r, &rp)
	default:
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
	}
}

// serveSubscriptionLevel handles the vault-less paths (name checks and the
// deleted-vault surface), returning true when it served the request.
func (h *VaultARMHandler) serveSubscriptionLevel(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) bool {
	switch {
	case isNameCheckPath(rp):
		h.checkNameAvailability(w, r, rp.ResourceType)
	case isDeletedVaultsPath(rp):
		h.serveDeletedVaults(w, r, rp)
	case isDeletedHSMPath(rp):
		h.serveDeletedHSMs(w, r, rp)
	default:
		return false
	}

	return true
}

// serveVaultChild handles the sub-resources of a vault (access policies and the
// vault children cloudemu does not model over ARM, which must never reach or
// overwrite the vault), returning true when it served the request.
func (h *VaultARMHandler) serveVaultChild(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) bool {
	if isAccessPolicyPath(rp) {
		h.serveAccessPolicy(w, r, rp)
		return true
	}

	return azurearm.GuardLeaf(w, r, rp, "secrets", "keys", "privateEndpointConnections")
}
