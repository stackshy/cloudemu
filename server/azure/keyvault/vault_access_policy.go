package keyvault

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

const (
	subAccessPolicies   = "accessPolicies"
	accessPolicyType    = vaultProviderName + "/vaults/accessPolicies"
	accessPolicyMaxPath = 3 // vaults/{v}/accessPolicies/{kind}
)

// accessPolicyJSON is the VaultAccessPolicyParameters body and response.
type accessPolicyJSON struct {
	ID         string `json:"id,omitempty"`
	Name       string `json:"name,omitempty"`
	Type       string `json:"type,omitempty"`
	Location   string `json:"location,omitempty"`
	Properties struct {
		AccessPolicies []vaultAccessPolicyJSON `json:"accessPolicies"`
	} `json:"properties"`
}

// isAccessPolicyPath reports whether rp is vaults/{v}/accessPolicies/{kind}.
func isAccessPolicyPath(rp *azurearm.ResourcePath) bool {
	return strings.EqualFold(rp.SubResource, subAccessPolicies) && rp.SubResourceName != "" &&
		!rp.IsExtension() && rp.Depth <= accessPolicyMaxPath
}

// serveAccessPolicy handles PUT vaults/{v}/accessPolicies/{add|replace|remove}
// (Vaults.UpdateAccessPolicy). Only the vault's access-policy list changes.
func (h *VaultARMHandler) serveAccessPolicy(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodPut {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	var body accessPolicyJSON
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	vault, update, err := h.vaults.AccessPolicyVault(r.Context(), rp.ResourceName, requestScope(rp), rp.SubResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	vault.Properties.AccessPolicies, err = h.vaults.UpdateVaultAccessPolicies(
		r.Context(), rp.ResourceName, update, accessPoliciesFromJSON(body.Properties.AccessPolicies))
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	kind := strings.ToLower(rp.SubResourceName)
	out := accessPolicyJSON{
		ID:       toVaultJSON(rp, vault).ID + "/accessPolicies/" + kind,
		Name:     kind,
		Type:     accessPolicyType,
		Location: vault.Location,
	}
	out.Properties.AccessPolicies = accessPoliciesToJSON(vault.Properties.AccessPolicies)

	azurearm.WriteJSON(w, http.StatusOK, out)
}
