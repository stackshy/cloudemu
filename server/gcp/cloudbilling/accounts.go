package cloudbilling

import (
	"net/http"

	billingprov "github.com/stackshy/cloudemu/v2/providers/gcp/cloudbilling"
	"github.com/stackshy/cloudemu/v2/server/wire/gcpiam"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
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
		if _, err := h.billing.GetAccount(id); err != nil {
			gcprest.WriteCErr(w, err)
			return
		}

		gcpiam.Serve(w, r, verb, billingAccountsName+id, h.iam)

		return
	}

	switch r.Method {
	case http.MethodGet:
		h.getAccount(w, rt)
	case http.MethodPatch:
		h.patchAccount(w, r, rt)
	default:
		writeUnsupported(w)
	}
}

func (h *Handler) listAccounts(w http.ResponseWriter, r *http.Request) {
	page, next := paginate(h.billing.ListAccounts(), r)
	gcprest.WriteJSON(w, http.StatusOK, listBillingAccountsResponse{BillingAccounts: page, NextPageToken: next})
}

func (h *Handler) getAccount(w http.ResponseWriter, rt route) {
	acct, err := h.billing.GetAccount(rt.accountID)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, acct)
}

func (h *Handler) createAccount(w http.ResponseWriter, r *http.Request) {
	var in billingprov.BillingAccount
	if !gcprest.DecodeJSON(w, r, &in) {
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, h.billing.CreateAccount(&in))
}

func (h *Handler) patchAccount(w http.ResponseWriter, r *http.Request, rt route) {
	var in billingprov.BillingAccount
	if !gcprest.DecodeJSON(w, r, &in) {
		return
	}

	acct, err := h.billing.PatchAccount(rt.accountID, in.DisplayName)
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

	linked, err := h.billing.LinkedProjects(rt.accountID)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	page, next := paginate(linked, r)
	gcprest.WriteJSON(w, http.StatusOK, listProjectBillingInfoResponse{ProjectBillingInfo: page, NextPageToken: next})
}
