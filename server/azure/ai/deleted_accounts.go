package ai

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	csdriver "github.com/stackshy/cloudemu/v2/services/azureai/driver"
)

func deletedAccountJSON(d *csdriver.DeletedAccount) map[string]any {
	out := accountJSON(&d.Account)
	props, _ := out["properties"].(map[string]any)
	props["deletionDate"] = d.DeletionDate
	props["scheduledPurgeDate"] = d.ScheduledPurgeDate

	return out
}

func deletedAccountGetJSON(d *csdriver.DeletedAccount, subscription, location string) map[string]any {
	out := deletedAccountJSON(d)
	out["id"] = "/subscriptions/" + subscription + "/providers/" + csProvider +
		"/locations/" + location + "/resourceGroups/" + d.Account.ResourceGroup +
		"/" + typeDeletedAccounts + "/" + d.Account.Name

	return out
}

const listEnvelopeKey = "value"

func (h *CognitiveServicesHandler) listDeletedAccounts(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodGet || rp.ResourceName != "" {
		writeMethodNotAllowed(w)

		return
	}

	items, err := h.svc.ListDeletedAccounts(r.Context())
	if err != nil {
		azurearm.WriteCErr(w, err)

		return
	}

	out := make([]map[string]any, 0, len(items))
	for i := range items {
		out = append(out, deletedAccountJSON(&items[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, map[string]any{listEnvelopeKey: out})
}

func (h *CognitiveServicesHandler) serveDeletedAccount(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	name := rp.Rest
	if rp.ResourceName == "" || rp.SubResourceName == "" || name == "" || strings.Contains(name, "/") {
		azurearm.RejectChild(w, r, rp)

		return
	}

	switch r.Method {
	case http.MethodGet:
		d, err := h.svc.GetDeletedAccount(r.Context(), rp.ResourceName, rp.SubResourceName, name)
		if err != nil {
			azurearm.WriteCErr(w, err)

			return
		}

		azurearm.WriteJSON(w, http.StatusOK, deletedAccountGetJSON(d, rp.Subscription, rp.ResourceName))
	case http.MethodDelete:
		if err := h.svc.PurgeDeletedAccount(r.Context(), rp.ResourceName, rp.SubResourceName, name); err != nil {
			if cerrors.IsNotFound(err) {
				w.WriteHeader(http.StatusNoContent)

				return
			}

			azurearm.WriteCErr(w, err)

			return
		}

		w.WriteHeader(http.StatusOK)
	default:
		writeMethodNotAllowed(w)
	}
}
