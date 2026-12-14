package keyvault

import (
	"net/http"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	secretsdriver "github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

const (
	typeDeletedVaults   = "deletedVaults"
	resourceLocations   = "locations"
	subOperationResults = "operationResults"
	actionPurge         = "purge"
	deletedVaultARMType = vaultProviderName + "/deletedVaults"
	purgeOperationID    = "purge"
)

// deletedVaultPropertiesJSON mirrors armkeyvault DeletedVaultProperties.
type deletedVaultPropertiesJSON struct {
	VaultID                string            `json:"vaultId"`
	Location               string            `json:"location"`
	DeletionDate           string            `json:"deletionDate"`
	ScheduledPurgeDate     string            `json:"scheduledPurgeDate"`
	PurgeProtectionEnabled *bool             `json:"purgeProtectionEnabled,omitempty"`
	Tags                   map[string]string `json:"tags,omitempty"`
}

// deletedVaultJSON mirrors the armkeyvault DeletedVault resource.
type deletedVaultJSON struct {
	ID         string                     `json:"id"`
	Name       string                     `json:"name"`
	Type       string                     `json:"type"`
	Properties deletedVaultPropertiesJSON `json:"properties"`
}

type deletedVaultListResult struct {
	Value []deletedVaultJSON `json:"value"`
}

func toDeletedVaultJSON(sub string, dv *secretsdriver.KVDeletedVault) deletedVaultJSON {
	v := &dv.Vault

	return deletedVaultJSON{
		ID:   "/subscriptions/" + sub + "/providers/" + vaultProviderName + "/locations/" + v.Location + "/deletedVaults/" + v.Name,
		Name: v.Name,
		Type: deletedVaultARMType,
		Properties: deletedVaultPropertiesJSON{
			VaultID:                azurearm.BuildResourceID(sub, v.Scope.ResourceGroup, vaultProviderName, vaultResourceType, v.Name),
			Location:               v.Location,
			DeletionDate:           dv.DeletionDate.Format(time.RFC3339),
			ScheduledPurgeDate:     dv.ScheduledPurgeDate.Format(time.RFC3339),
			PurgeProtectionEnabled: v.Properties.EnablePurgeProtection,
			Tags:                   v.Tags,
		},
	}
}

// isDeletedVaultsPath reports whether rp is the deleted-vault surface:
// locations/{l}/deletedVaults[/{n}[/purge]], the subscription deletedVaults
// list, or the purge operation-result poll locations/{l}/operationResults/{id}.
func isDeletedVaultsPath(rp *azurearm.ResourcePath) bool {
	return rp.ResourceType == typeDeletedVaults ||
		(rp.ResourceType == resourceLocations &&
			(rp.SubResource == typeDeletedVaults || rp.SubResource == subOperationResults))
}

// serveDeletedVaults answers the deleted-vault surface (Vaults.GetDeleted,
// ListDeleted, BeginPurgeDeleted).
func (h *VaultARMHandler) serveDeletedVaults(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	switch {
	case rp.ResourceType == typeDeletedVaults && rp.ResourceName == "",
		rp.SubResource == typeDeletedVaults && rp.SubResourceName == "":
		h.listDeletedVaults(w, r, rp)
	case rp.SubResource == subOperationResults:
		h.purgeOperationResult(w, r)
	case rp.SubResourceAction == actionPurge:
		h.purgeDeletedVault(w, r, rp)
	case rp.SubResourceName != "" && rp.SubResourceAction == "":
		h.getDeletedVault(w, r, rp)
	default:
		azurearm.WriteError(w, http.StatusNotFound, "ResourceNotFound", "unsupported deleted vault path")
	}
}

func (h *VaultARMHandler) listDeletedVaults(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodGet {
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
		return
	}

	list, err := h.vaults.ListDeletedVaults(r.Context(), rp.Subscription)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := make([]deletedVaultJSON, 0, len(list))
	for i := range list {
		out = append(out, toDeletedVaultJSON(rp.Subscription, &list[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, deletedVaultListResult{Value: out})
}

func (h *VaultARMHandler) getDeletedVault(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodGet {
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
		return
	}

	dv, err := h.vaults.GetDeletedVault(r.Context(), rp.Subscription, rp.ResourceName, rp.SubResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toDeletedVaultJSON(rp.Subscription, dv))
}

// purgeDeletedVault handles POST .../purge. Real ARM answers 202 with a
// Location the SDK polls; the purge already ran in memory, so the poll
// endpoint reports success at once.
func (h *VaultARMHandler) purgeDeletedVault(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodPost {
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
		return
	}

	if err := h.vaults.PurgeDeletedVault(r.Context(), rp.Subscription, rp.ResourceName, rp.SubResourceName); err != nil {
		writeDeletedVaultErr(w, err)
		return
	}

	base := "http://" + r.Host
	if r.TLS != nil {
		base = "https://" + r.Host
	}

	w.Header().Set("Location", base+"/subscriptions/"+rp.Subscription+"/providers/"+vaultProviderName+
		"/locations/"+rp.ResourceName+"/"+subOperationResults+"/"+purgeOperationID)
	w.Header().Set("Retry-After", "0")
	w.WriteHeader(http.StatusAccepted)
}

func (*VaultARMHandler) purgeOperationResult(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
		return
	}

	w.WriteHeader(http.StatusOK)
}

// writeDeletedVaultErr maps a purge failure: a purge-protected vault is a 409
// ConflictError, anything else follows the shared mapping.
func writeDeletedVaultErr(w http.ResponseWriter, err error) {
	if cerrors.IsFailedPrecondition(err) {
		azurearm.WriteError(w, http.StatusConflict, "ConflictError", err.Error())
		return
	}

	azurearm.WriteCErr(w, err)
}
