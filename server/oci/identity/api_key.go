package identity

import (
	"context"
	"net/http"
	"strings"

	identityprovider "github.com/stackshy/cloudemu/v2/providers/oci/identity"
	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
)

// segAPIKeys is the API key collection below a user.
const segAPIKeys = "apiKeys"

// kindAPIKey names an API key in error messages.
const kindAPIKey = "API key"

// APIKeys is a user's API signing keys, the public keys its request
// signatures verify against. *providers/oci/identity.Mock satisfies it.
type APIKeys interface {
	UploadAPIKey(ctx context.Context, userID, keyPEM string) (*identityprovider.APIKeyInfo, error)
	ListAPIKeys(ctx context.Context, userID string) ([]identityprovider.APIKeyInfo, error)
	DeleteAPIKey(ctx context.Context, userID, fingerprint string) error
}

// apiKeyJSON is OCI's ApiKey.
type apiKeyJSON struct {
	KeyID          string `json:"keyId"`
	KeyValue       string `json:"keyValue"`
	Fingerprint    string `json:"fingerprint"`
	UserID         string `json:"userId"`
	TimeCreated    string `json:"timeCreated"`
	LifecycleState string `json:"lifecycleState"`
}

// createAPIKeyBody is OCI's CreateApiKeyDetails.
type createAPIKeyBody struct {
	Key string `json:"key"`
}

// apiKeyRoute splits /20160918/users/{userId}/apiKeys[/{fingerprint}].
func apiKeyRoute(urlPath string) (userID, fp string, ok bool) {
	rest, found := strings.CutPrefix(urlPath, pathPrefix+segUsers+"/")
	if !found {
		return "", "", false
	}

	parts := strings.Split(strings.Trim(rest, "/"), "/")

	switch {
	case len(parts) == 2 && parts[1] == segAPIKeys:
		return parts[0], "", parts[0] != ""
	case len(parts) == 3 && parts[1] == segAPIKeys:
		return parts[0], parts[2], parts[0] != "" && parts[2] != ""
	default:
		return "", "", false
	}
}

// routeAPIKey serves UploadApiKey, ListApiKeys and DeleteApiKey.
func (h *Handler) routeAPIKey(w http.ResponseWriter, r *http.Request, userID, fp string) {
	if h.apiKeys == nil {
		capabilityMissing(w, r, kindAPIKey)
		return
	}

	switch {
	case fp == "" && r.Method == http.MethodPost:
		h.uploadAPIKey(w, r, userID)
	case fp == "" && r.Method == http.MethodGet:
		h.listAPIKeys(w, r, userID)
	case fp != "" && r.Method == http.MethodDelete:
		if err := h.apiKeys.DeleteAPIKey(r.Context(), userID, fp); err != nil {
			ocirest.WriteDriverError(w, r, err)
			return
		}

		ocirest.WriteJSON(w, r, http.StatusNoContent, nil)
	default:
		methodNotAllowed(w, r, kindAPIKey)
	}
}

func (h *Handler) uploadAPIKey(w http.ResponseWriter, r *http.Request, userID string) {
	var body createAPIKeyBody
	if !ocirest.DecodeJSON(w, r, &body) {
		return
	}

	if body.Key == "" {
		ocirest.WriteError(w, r, http.StatusBadRequest, codeInvalidParameter, "key is required")
		return
	}

	info, err := h.apiKeys.UploadAPIKey(r.Context(), userID, body.Key)
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, toAPIKeyJSON(info))
}

func (h *Handler) listAPIKeys(w http.ResponseWriter, r *http.Request, userID string) {
	keys, err := h.apiKeys.ListAPIKeys(r.Context(), userID)
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	out := make([]apiKeyJSON, len(keys))
	for i := range keys {
		out[i] = toAPIKeyJSON(&keys[i])
	}

	ocirest.WriteJSON(w, r, http.StatusOK, out)
}

func toAPIKeyJSON(k *identityprovider.APIKeyInfo) apiKeyJSON {
	return apiKeyJSON{
		KeyID: k.KeyID, KeyValue: k.KeyValue, Fingerprint: k.Fingerprint, UserID: k.UserID,
		TimeCreated: k.TimeCreated, LifecycleState: k.LifecycleState,
	}
}
