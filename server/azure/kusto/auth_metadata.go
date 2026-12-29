package kusto

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/azure/aad"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// pathAuthMetadata tells a Kusto client where to sign in. The SDKs read it
// before their first token request, so it needs no token.
const pathAuthMetadata = "/v1/rest/auth/metadata"

// Fixed values of the public cloud. firstPartyTenant is Microsoft's own tenant.
const (
	kustoClientAppID       = "db662dc1-0cfe-4e1c-a843-19a68e65be58"
	kustoClientRedirectURI = "https://microsoft/kustoclient"
	kustoServiceResourceID = "https://kusto.kusto.windows.net"
	firstPartyTenant       = "f8cdef31-a31e-4b4a-93e4-5f571e91255a"
)

type authMetadata struct {
	AzureAD azureADMetadata `json:"AzureAD"`
}

type azureADMetadata struct {
	LoginEndpoint          string `json:"LoginEndpoint"`
	LoginMfaRequired       bool   `json:"LoginMfaRequired"`
	KustoClientAppID       string `json:"KustoClientAppId"`
	KustoClientRedirectURI string `json:"KustoClientRedirectUri"`
	KustoServiceResourceID string `json:"KustoServiceResourceId"`
	FirstPartyAuthorityURL string `json:"FirstPartyAuthorityUrl"`
}

// isAuthMetadataRequest reports whether r reads the sign-in settings.
func isAuthMetadataRequest(r *http.Request) bool {
	return r.Method == http.MethodGet && dataPath(r.URL.Path) == pathAuthMetadata
}

// serveAuthMetadata names the emulator as the sign-in endpoint, so that a
// client never sends its credentials to the real one.
func serveAuthMetadata(w http.ResponseWriter, r *http.Request) {
	login := aad.LoginEndpoint(r)

	azurearm.WriteJSON(w, http.StatusOK, authMetadata{AzureAD: azureADMetadata{
		LoginEndpoint:          login,
		KustoClientAppID:       kustoClientAppID,
		KustoClientRedirectURI: kustoClientRedirectURI,
		KustoServiceResourceID: kustoServiceResourceID,
		FirstPartyAuthorityURL: login + "/" + firstPartyTenant,
	}})
}
