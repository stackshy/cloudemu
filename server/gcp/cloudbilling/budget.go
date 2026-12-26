package cloudbilling

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	"github.com/stackshy/cloudemu/v2/services/cloudbilling/driver"
)

// serveBudgetCollection dispatches /v1/billingAccounts/{id}/budgets.
func (h *Handler) serveBudgetCollection(w http.ResponseWriter, r *http.Request, rt route) {
	switch r.Method {
	case http.MethodGet:
		h.listBudgets(w, r, rt)
	case http.MethodPost:
		h.createBudget(w, r, rt)
	default:
		writeUnsupported(w)
	}
}

// serveBudget dispatches /v1/billingAccounts/{id}/budgets/{budgetId}.
func (h *Handler) serveBudget(w http.ResponseWriter, r *http.Request, rt route) {
	switch r.Method {
	case http.MethodGet:
		h.getBudget(w, r, rt)
	case http.MethodPatch:
		h.patchBudget(w, r, rt)
	case http.MethodDelete:
		h.deleteBudget(w, r, rt)
	default:
		writeUnsupported(w)
	}
}

func (h *Handler) createBudget(w http.ResponseWriter, r *http.Request, rt route) {
	var in driver.Budget
	if !gcprest.DecodeJSON(w, r, &in) {
		return
	}

	b, err := h.billing.CreateBudget(r.Context(), rt.accountID, &in)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, b)
}

func (h *Handler) listBudgets(w http.ResponseWriter, r *http.Request, rt route) {
	all, err := h.billing.ListBudgets(r.Context(), rt.accountID)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	page, next := paginate(all, r)
	gcprest.WriteJSON(w, http.StatusOK, listBudgetsResponse{Budgets: page, NextPageToken: next})
}

func (h *Handler) getBudget(w http.ResponseWriter, r *http.Request, rt route) {
	b, err := h.billing.GetBudget(r.Context(), rt.accountID, rt.budgetID)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, b)
}

func (h *Handler) patchBudget(w http.ResponseWriter, r *http.Request, rt route) {
	var in driver.Budget
	if !gcprest.DecodeJSON(w, r, &in) {
		return
	}

	b, err := h.billing.PatchBudget(r.Context(), rt.accountID, rt.budgetID, &in)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, b)
}

func (h *Handler) deleteBudget(w http.ResponseWriter, r *http.Request, rt route) {
	if err := h.billing.DeleteBudget(r.Context(), rt.accountID, rt.budgetID); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, struct{}{})
}
