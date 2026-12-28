package keyvault

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/scope"
	secretsdriver "github.com/stackshy/cloudemu/v2/services/secrets/driver"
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

	kind := secretsdriver.KVAccessPolicyUpdateKind(strings.ToLower(rp.SubResourceName))
	switch kind {
	case secretsdriver.KVAccessPolicyAdd, secretsdriver.KVAccessPolicyReplace, secretsdriver.KVAccessPolicyRemove:
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonBadRequest,
			"The access policy update kind '"+rp.SubResourceName+"' is invalid. Valid values are add, replace and remove."))
		return
	}

	var body accessPolicyJSON
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	vault, err := h.vaults.GetVault(r.Context(), rp.ResourceName)
	if err != nil || !vault.Scope.Matches(scope.Scope{Subscription: rp.Subscription, ResourceGroup: rp.ResourceGroup}) {
		azurearm.WriteCErr(w, cerrors.New(cerrors.NotFound, "vault "+rp.ResourceName+" not found in resource group "+rp.ResourceGroup))
		return
	}

	list, err := h.vaults.UpdateVaultAccessPolicies(r.Context(), rp.ResourceName, kind,
		accessPoliciesFromJSON(body.Properties.AccessPolicies))
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := accessPolicyJSON{
		ID:       toVaultJSON(rp, vault).ID + "/accessPolicies/" + string(kind),
		Name:     string(kind),
		Type:     accessPolicyType,
		Location: vault.Location,
	}
	out.Properties.AccessPolicies = accessPoliciesToJSON(list)

	azurearm.WriteJSON(w, http.StatusOK, out)
}
