package keyvault

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/scope"
	secretsdriver "github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// requestScope is the resource scope carried by the request path.
func requestScope(rp *azurearm.ResourcePath) scope.Scope {
	return scope.Scope{Subscription: rp.Subscription, ResourceGroup: rp.ResourceGroup}
}

// createOrUpdateVault handles PUT (Vaults.BeginCreateOrUpdate). The LRO
// completes inline: returning 200/201 with the resource body terminates the
// SDK's poller on the first response. A first create returns 201, a replace of
// an existing vault returns 200, matching real ARM.
func (h *VaultARMHandler) createOrUpdateVault(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var body vaultJSON
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	_, getErr := h.vaults.GetVault(r.Context(), rp.ResourceName)
	existed := getErr == nil

	info, err := h.vaults.CreateOrUpdateVault(r.Context(), vaultConfigFromJSON(rp, &body))
	if cerrors.IsAlreadyExists(err) {
		// The name is soft-deleted and the request is not a recover.
		azurearm.WriteCErr(w, wire.WithReason(err, azurearm.ReasonConflictError))
		return
	}

	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	status := http.StatusCreated
	if existed {
		status = http.StatusOK
	}

	azurearm.WriteJSON(w, status, toVaultJSON(rp, info))
}

// getVault handles GET on a single resource (Vaults.Get).
func (h *VaultARMHandler) getVault(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	info, err := h.vaults.GetVaultInScope(r.Context(), rp.ResourceName, requestScope(rp))
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toVaultJSON(rp, info))
}

// deleteVault handles DELETE (Vaults.Delete). Returning 200 with an empty body
// completes the SDK's poller on the first response.
func (h *VaultARMHandler) deleteVault(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	// Enforce the request's resource-group scope before deleting, so a vault is
	// never removed through a path that names a different group than it lives in.
	if _, err := h.vaults.GetVaultInScope(r.Context(), rp.ResourceName, requestScope(rp)); err != nil {
		if cerrors.IsNotFound(err) {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		azurearm.WriteCErr(w, err)
		return
	}

	if derr := h.vaults.DeleteVault(r.Context(), rp.ResourceName); derr != nil {
		azurearm.WriteCErr(w, derr)
		return
	}

	w.WriteHeader(http.StatusOK)
}

// updateVault handles PATCH (Vaults.Update). Unlike PUT (a full replace), PATCH
// merges: only fields present in the request body change, everything else on
// the stored vault is left as-is. Real ARM answers 200 with the merged
// resource; a vault that does not exist, or exists under a different resource
// group, 404s the same way GET/DELETE do.
func (h *VaultARMHandler) updateVault(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var body vaultJSON
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	// The merge runs inside the provider's atomic update, so a concurrent
	// accessPolicies change is never lost.
	info, err := h.vaults.UpdateVaultInScope(r.Context(), rp.ResourceName, requestScope(rp), func(v *secretsdriver.KVVaultInfo) error {
		if body.Tags != nil {
			v.Tags = body.Tags
		}

		if body.Properties != nil {
			v.Properties = mergeVaultProperties(&v.Properties, body.Properties)
		}

		return nil
	})
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toVaultJSON(rp, info))
}

// listVaults handles GET on the collection (Vaults.ListByResourceGroup /
// ListBySubscription). The filter carries the path's subscription and, for
// RG-level lists, its resource group; subscription-level lists leave the
// resource group empty so the filter spans the subscription's groups.
func (h *VaultARMHandler) listVaults(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	infos, err := h.vaults.ListVaults(r.Context(), requestScope(rp))
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := make([]vaultJSON, 0, len(infos))
	for i := range infos {
		out = append(out, toVaultJSON(rp, &infos[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, vaultListResult{Value: out})
}
