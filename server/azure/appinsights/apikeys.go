package appinsights

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/insightscomponents/driver"
)

const (
	subAPIKeys = "ApiKeys"
	// apiKeyMaxDepth is the deepest API key route: components/{c}/ApiKeys/{id}.
	apiKeyMaxDepth = 3
)

// apiKeyRequest is the API Keys - Create body.
type apiKeyRequest struct {
	Name                  string   `json:"name"`
	LinkedReadProperties  []string `json:"linkedReadProperties"`
	LinkedWriteProperties []string `json:"linkedWriteProperties"`
}

// serveAPIKeys serves the components API keys:
//
//	GET    .../components/{c}/ApiKeys       : API Keys - List
//	POST   .../components/{c}/ApiKeys       : API Keys - Create (returns the key once)
//	GET    .../components/{c}/ApiKeys/{id}  : API Keys - Get
//	DELETE .../components/{c}/ApiKeys/{id}  : API Keys - Delete (returns the deleted key)
func (h *Handler) serveAPIKeys(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	switch {
	case rp.SubResourceName == "" && r.Method == http.MethodGet:
		h.listAPIKeys(w, r, rp)
	case rp.SubResourceName == "" && r.Method == http.MethodPost:
		h.createAPIKey(w, r, rp)
	case rp.SubResourceName != "" && r.Method == http.MethodGet:
		h.getAPIKey(w, r, rp)
	case rp.SubResourceName != "" && r.Method == http.MethodDelete:
		h.deleteAPIKey(w, r, rp)
	default:
		if h.exists(w, r, rp, writeAPIKeyErr) {
			azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
		}
	}
}

func (h *Handler) createAPIKey(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var req apiKeyRequest
	if !azurearm.DecodeJSONFor(w, r, &req, func() bool { return h.exists(w, r, rp, writeAPIKeyErr) }) {
		return
	}

	key, err := h.components.CreateAPIKey(r.Context(), refOf(rp), &driver.APIKeyInput{
		Name:                  req.Name,
		LinkedReadProperties:  req.LinkedReadProperties,
		LinkedWriteProperties: req.LinkedWriteProperties,
	})
	if err != nil {
		writeAPIKeyErr(w, rp, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, apiKeyJSON(key, true))
}

func (h *Handler) listAPIKeys(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	keys, err := h.components.ListAPIKeys(r.Context(), refOf(rp))
	if err != nil {
		writeAPIKeyErr(w, rp, err)
		return
	}

	value := make([]map[string]any, 0, len(keys))
	for i := range keys {
		value = append(value, apiKeyJSON(&keys[i], false))
	}

	azurearm.WriteJSON(w, http.StatusOK, map[string]any{"value": value})
}

func (h *Handler) getAPIKey(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	key, err := h.components.GetAPIKey(r.Context(), refOf(rp), rp.SubResourceName)
	if err != nil {
		writeAPIKeyErr(w, rp, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, apiKeyJSON(key, false))
}

func (h *Handler) deleteAPIKey(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	key, err := h.components.DeleteAPIKey(r.Context(), refOf(rp), rp.SubResourceName)
	if err != nil {
		writeAPIKeyErr(w, rp, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, apiKeyJSON(key, false))
}

// writeAPIKeyErr writes the error of an API key operation: a missing key and a
// missing component answer 404 with different messages.
func writeAPIKeyErr(w http.ResponseWriter, rp *azurearm.ResourcePath, err error) {
	switch {
	case cerrors.ReasonOf(err) == driver.ReasonAPIKeyNotFound:
		writeAPIKeyNotFound(w, rp)
	case cerrors.IsNotFound(err):
		azurearm.WriteCErr(w, cerrors.New(cerrors.NotFound,
			"The Resource 'Microsoft.Insights/components/"+rp.ResourceName+"' under resource group '"+rp.ResourceGroup+"' was not found."))
	default:
		azurearm.WriteCErr(w, err)
	}
}

func writeAPIKeyNotFound(w http.ResponseWriter, rp *azurearm.ResourcePath) {
	azurearm.WriteCErr(w, cerrors.New(cerrors.NotFound, "The API key '"+rp.SubResourceName+"' was not found."))
}

// apiKeyJSON renders an API key. The secret is only part of the create answer.
func apiKeyJSON(k *driver.APIKey, withSecret bool) map[string]any {
	out := map[string]any{
		"id":                    k.ID,
		"name":                  k.Name,
		"createdDate":           k.CreatedDate,
		"linkedReadProperties":  nonNil(k.LinkedReadProperties),
		"linkedWriteProperties": nonNil(k.LinkedWriteProperties),
	}

	if withSecret {
		out["apiKey"] = k.Key
	}

	return out
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}

	return s
}
