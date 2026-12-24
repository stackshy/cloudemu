package appinsights

import (
	"net/http"

	aiprov "github.com/stackshy/cloudemu/v2/providers/azure/insightscomponents"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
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
	if _, ok := h.store.Get(rp.Subscription, rp.ResourceGroup, rp.ResourceName); !ok {
		azurearm.WriteError(w, http.StatusNotFound, "ResourceNotFound",
			"The Resource 'Microsoft.Insights/components/"+rp.ResourceName+"' under resource group '"+rp.ResourceGroup+"' was not found.")

		return
	}

	switch {
	case rp.SubResourceName == "" && r.Method == http.MethodGet:
		h.listAPIKeys(w, rp)
	case rp.SubResourceName == "" && r.Method == http.MethodPost:
		h.createAPIKey(w, r, rp)
	case rp.SubResourceName != "" && r.Method == http.MethodGet:
		h.getAPIKey(w, rp)
	case rp.SubResourceName != "" && r.Method == http.MethodDelete:
		h.deleteAPIKey(w, rp)
	default:
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
	}
}

func componentID(rp *azurearm.ResourcePath) string {
	return azurearm.BuildResourceID(rp.Subscription, rp.ResourceGroup, providerName, typeComponent, rp.ResourceName)
}

func (h *Handler) createAPIKey(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var req apiKeyRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	cid := componentID(rp)
	keyID := azurearm.ETag("appinsights-apikey", cid, req.Name, nowISO8601())

	key, err := h.store.CreateAPIKey(rp.Subscription, rp.ResourceGroup, rp.ResourceName, cid, &aiprov.APIKey{
		ID:                    cid + "/apikeys/" + keyID,
		Name:                  req.Name,
		CreatedDate:           nowISO8601(),
		LinkedReadProperties:  req.LinkedReadProperties,
		LinkedWriteProperties: req.LinkedWriteProperties,
	})
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, apiKeyJSON(key, true))
}

func (h *Handler) listAPIKeys(w http.ResponseWriter, rp *azurearm.ResourcePath) {
	c, _ := h.store.Get(rp.Subscription, rp.ResourceGroup, rp.ResourceName)

	value := make([]map[string]any, 0, len(c.APIKeys))
	for i := range c.APIKeys {
		value = append(value, apiKeyJSON(&c.APIKeys[i], false))
	}

	azurearm.WriteJSON(w, http.StatusOK, map[string]any{"value": value})
}

func (h *Handler) getAPIKey(w http.ResponseWriter, rp *azurearm.ResourcePath) {
	key, ok := h.store.APIKeyByID(rp.Subscription, rp.ResourceGroup, rp.ResourceName, keyIDFor(rp))
	if !ok {
		writeAPIKeyNotFound(w, rp)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, apiKeyJSON(key, false))
}

func (h *Handler) deleteAPIKey(w http.ResponseWriter, rp *azurearm.ResourcePath) {
	key, ok := h.store.DeleteAPIKey(rp.Subscription, rp.ResourceGroup, rp.ResourceName, keyIDFor(rp))
	if !ok {
		writeAPIKeyNotFound(w, rp)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, apiKeyJSON(key, false))
}

// keyIDFor is the stored id of the key the path names.
func keyIDFor(rp *azurearm.ResourcePath) string {
	return componentID(rp) + "/apikeys/" + rp.SubResourceName
}

func writeAPIKeyNotFound(w http.ResponseWriter, rp *azurearm.ResourcePath) {
	azurearm.WriteError(w, http.StatusNotFound, "ResourceNotFound", "The API key '"+rp.SubResourceName+"' was not found.")
}

// apiKeyJSON renders an API key. The secret is only part of the create answer.
func apiKeyJSON(k *aiprov.APIKey, withSecret bool) map[string]any {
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
