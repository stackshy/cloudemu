package cloudbilling

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/gcpiam"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	"github.com/stackshy/cloudemu/v2/services/cloudbilling/driver"
)

// serveAccountCollection dispatches /v1/billingAccounts.
func (h *Handler) serveAccountCollection(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		h.listAccounts(w, r)
	case http.MethodPost:
		h.createAccount(w, r)
	default:
		writeUnsupported(w)
	}
}

// serveAccount dispatches /v1/billingAccounts/{id} and its IAM verbs
// (/v1/billingAccounts/{id}:getIamPolicy, GET or POST, and the POST
// :setIamPolicy / :testIamPermissions).
func (h *Handler) serveAccount(w http.ResponseWriter, r *http.Request, rt route) {
	if id, verb := gcpiam.SplitVerb(rt.accountID); verb != "" {
		if _, err := h.billing.GetBillingAccount(r.Context(), id); err != nil {
			gcprest.WriteCErr(w, err)
			return
		}

		gcpiam.Serve(w, r, verb, driver.AccountsPrefix+id, h.iam)

		return
	}

	switch r.Method {
	case http.MethodGet:
		h.getAccount(w, r, rt)
	case http.MethodPatch:
		h.patchAccount(w, r, rt)
	default:
		writeUnsupported(w)
	}
}

func (h *Handler) listAccounts(w http.ResponseWriter, r *http.Request) {
	all, err := h.billing.ListBillingAccounts(r.Context())
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	page, next := paginate(all, r)
	gcprest.WriteJSON(w, http.StatusOK, listBillingAccountsResponse{BillingAccounts: page, NextPageToken: next})
}

func (h *Handler) getAccount(w http.ResponseWriter, r *http.Request, rt route) {
	acct, err := h.billing.GetBillingAccount(r.Context(), rt.accountID)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, acct)
}

func (h *Handler) createAccount(w http.ResponseWriter, r *http.Request) {
	var in driver.BillingAccount
	if !gcprest.DecodeJSON(w, r, &in) {
		return
	}

	acct, err := h.billing.CreateBillingAccount(r.Context(), &in)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, acct)
}

func (h *Handler) patchAccount(w http.ResponseWriter, r *http.Request, rt route) {
	var in driver.BillingAccount
	if !gcprest.DecodeJSON(w, r, &in) {
		return
	}

	acct, err := h.billing.PatchBillingAccount(r.Context(), rt.accountID, in.DisplayName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, acct)
}

// serveAccountProjects lists the projects linked to a billing account.
func (h *Handler) serveAccountProjects(w http.ResponseWriter, r *http.Request, rt route) {
	if r.Method != http.MethodGet {
		writeUnsupported(w)
		return
	}

	linked, err := h.billing.ListProjectBillingInfo(r.Context(), rt.accountID)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	page, next := paginate(linked, r)
	gcprest.WriteJSON(w, http.StatusOK, listProjectBillingInfoResponse{ProjectBillingInfo: page, NextPageToken: next})
}
