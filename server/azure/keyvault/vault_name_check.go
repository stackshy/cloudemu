package keyvault

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

const (
	checkNameAvailabilityType = "checkNameAvailability"
	checkMhsmNameType         = "checkMhsmNameAvailability"
)

// nameCheckRequest is the VaultCheckNameAvailabilityParameters body.
type nameCheckRequest struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// nameCheckResponse is the CheckNameAvailabilityResult body. Reason and
// Message are only returned when the name is unavailable.
type nameCheckResponse struct {
	NameAvailable bool   `json:"nameAvailable"`
	Reason        string `json:"reason,omitempty"`
	Message       string `json:"message,omitempty"`
}

func isNameCheckPath(rp *azurearm.ResourcePath) bool {
	return (rp.ResourceType == checkNameAvailabilityType || rp.ResourceType == checkMhsmNameType) && rp.ResourceGroup == ""
}

// checkNameAvailability handles POST /subscriptions/{s}/providers/
// Microsoft.KeyVault/checkNameAvailability (Vaults.CheckNameAvailability).
func (h *VaultARMHandler) checkNameAvailability(w http.ResponseWriter, r *http.Request, rt string) {
	if r.Method != http.MethodPost {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	var body nameCheckRequest
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	check := h.vaults.CheckVaultNameAvailability
	if strings.EqualFold(rt, checkMhsmNameType) {
		check = h.vaults.CheckManagedHSMNameAvailability
	}

	res := check(r.Context(), body.Name)

	azurearm.WriteJSON(w, http.StatusOK, nameCheckResponse{
		NameAvailable: res.Available, Reason: res.Reason, Message: res.Message,
	})
}
