package grafana

import (
	"net/http"
	"strconv"

	"github.com/stackshy/cloudemu/v2/services/grafana/driver"
)

// serviceAccountRef identifies a service account in a response.
type serviceAccountRef struct {
	WorkspaceID      string `json:"workspaceId"`
	ServiceAccountID string `json:"serviceAccountId"`
}

type createServiceAccountResponse struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Role        string `json:"grafanaRole"`
	WorkspaceID string `json:"workspaceId"`
}

// serviceAccountSummary is a ServiceAccountSummary. IsDisabled is a string in
// the API model.
type serviceAccountSummary struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Role       string `json:"grafanaRole"`
	IsDisabled string `json:"isDisabled"`
}

type listServiceAccountsResponse struct {
	WorkspaceID     string                  `json:"workspaceId"`
	ServiceAccounts []serviceAccountSummary `json:"serviceAccounts"`
	NextToken       string                  `json:"nextToken,omitempty"`
}

// tokenWithKey is a ServiceAccountTokenSummaryWithKey, the only shape that
// carries the secret.
type tokenWithKey struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Key  string `json:"key"`
}

type createTokenResponse struct {
	serviceAccountRef
	Token tokenWithKey `json:"serviceAccountToken"`
}

type deleteTokenResponse struct {
	serviceAccountRef
	TokenID string `json:"tokenId"`
}

type tokenSummary struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	CreatedAt *float64 `json:"createdAt"`
	ExpiresAt *float64 `json:"expiresAt"`
}

type listTokensResponse struct {
	serviceAccountRef
	Tokens    []tokenSummary `json:"serviceAccountTokens"`
	NextToken string         `json:"nextToken,omitempty"`
}

func (h *Handler) createServiceAccount(w http.ResponseWriter, r *http.Request, segs []string) {
	var in driver.CreateServiceAccountInput
	if !decodeBody(w, r, &in) {
		return
	}

	in.WorkspaceID = segs[segWorkspace]

	sa, err := h.g.CreateWorkspaceServiceAccount(r.Context(), &in)
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, http.StatusOK, createServiceAccountResponse{
		ID: sa.ID, Name: sa.Name, Role: sa.Role, WorkspaceID: in.WorkspaceID,
	})
}

func (h *Handler) deleteServiceAccount(w http.ResponseWriter, r *http.Request, segs []string) {
	workspaceID, accountID := segs[segWorkspace], segs[segChild]

	if err := h.g.DeleteWorkspaceServiceAccount(r.Context(), workspaceID, accountID); err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, http.StatusOK, serviceAccountRef{WorkspaceID: workspaceID, ServiceAccountID: accountID})
}

func (h *Handler) listServiceAccounts(w http.ResponseWriter, r *http.Request, segs []string) {
	page, ok := pageParams(w, r)
	if !ok {
		return
	}

	workspaceID := segs[segWorkspace]

	accounts, next, err := h.g.ListWorkspaceServiceAccounts(r.Context(), workspaceID, page)
	if err != nil {
		writeErr(w, err)

		return
	}

	summaries := make([]serviceAccountSummary, 0, len(accounts))
	for _, sa := range accounts {
		summaries = append(summaries, serviceAccountSummary{
			ID: sa.ID, Name: sa.Name, Role: sa.Role, IsDisabled: strconv.FormatBool(sa.Disabled),
		})
	}

	writeJSON(w, http.StatusOK, listServiceAccountsResponse{
		WorkspaceID: workspaceID, ServiceAccounts: summaries, NextToken: next,
	})
}

func (h *Handler) createServiceAccountToken(w http.ResponseWriter, r *http.Request, segs []string) {
	var in driver.CreateServiceAccountTokenInput
	if !decodeBody(w, r, &in) {
		return
	}

	in.WorkspaceID, in.ServiceAccountID = segs[segWorkspace], segs[segChild]

	token, key, err := h.g.CreateWorkspaceServiceAccountToken(r.Context(), &in)
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, http.StatusOK, createTokenResponse{
		serviceAccountRef: serviceAccountRef{WorkspaceID: in.WorkspaceID, ServiceAccountID: in.ServiceAccountID},
		Token:             tokenWithKey{ID: token.ID, Name: token.Name, Key: key},
	})
}

func (h *Handler) deleteServiceAccountToken(w http.ResponseWriter, r *http.Request, segs []string) {
	workspaceID, accountID, tokenID := segs[segWorkspace], segs[segChild], segs[segLeaf]

	if err := h.g.DeleteWorkspaceServiceAccountToken(r.Context(), workspaceID, accountID, tokenID); err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, http.StatusOK, deleteTokenResponse{
		serviceAccountRef: serviceAccountRef{WorkspaceID: workspaceID, ServiceAccountID: accountID},
		TokenID:           tokenID,
	})
}

// listServiceAccountTokens lists token summaries. The key is only in the create
// response.
func (h *Handler) listServiceAccountTokens(w http.ResponseWriter, r *http.Request, segs []string) {
	page, ok := pageParams(w, r)
	if !ok {
		return
	}

	workspaceID, accountID := segs[segWorkspace], segs[segChild]

	tokens, next, err := h.g.ListWorkspaceServiceAccountTokens(r.Context(), workspaceID, accountID, page)
	if err != nil {
		writeErr(w, err)

		return
	}

	summaries := make([]tokenSummary, 0, len(tokens))
	for i := range tokens {
		summaries = append(summaries, tokenSummary{
			ID:        tokens[i].ID,
			Name:      tokens[i].Name,
			CreatedAt: epochOrNil(tokens[i].CreatedAt),
			ExpiresAt: epochOrNil(tokens[i].ExpiresAt),
		})
	}

	writeJSON(w, http.StatusOK, listTokensResponse{
		serviceAccountRef: serviceAccountRef{WorkspaceID: workspaceID, ServiceAccountID: accountID},
		Tokens:            summaries,
		NextToken:         next,
	})
}
