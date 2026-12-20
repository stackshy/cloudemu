package aad

import (
	"net/http"
	"regexp"
	"strings"
)

// OpenID Connect discovery paths, relative to /{tenant}. MSAL (and so `az
// login`) fetches the v2 document before it requests a token; ADAL-era clients
// use the v1 one. The keys paths are the documents' jwks_uri.
const (
	oidcConfigSuffixV2 = "/v2.0/.well-known/openid-configuration"
	oidcConfigSuffixV1 = "/.well-known/openid-configuration"
	keysSuffixV2       = "/discovery/v2.0/keys"
	keysSuffixV1       = "/discovery/keys"
)

// multiTenantIssuer is the issuer Entra publishes for the common,
// organizations and consumers endpoints: a literal {tenantid} placeholder.
const multiTenantIssuer = "{tenantid}"

// guidPattern matches a tenant GUID.
var guidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// OpenIDHandler serves the Entra ID OpenID Connect discovery documents and their
// JWKS endpoints, so a client that discovers its token endpoint (MSAL, and so
// `az login --service-principal`) finds the emulator's existing token endpoint.
// Every URL in a document points back at the host the request arrived on.
type OpenIDHandler struct{}

// NewOpenID returns the OpenID discovery handler.
func NewOpenID() *OpenIDHandler {
	return &OpenIDHandler{}
}

// Matches claims GET /{tenant}/[v2.0/].well-known/openid-configuration and
// GET /{tenant}/discovery/[v2.0/]keys. The discovery documents accept any single
// tenant segment (a GUID, a domain, common, organizations). The keys paths match
// only a tenant GUID or a multi-tenant name, so /{account}/discovery/keys (an
// account-prefixed blob URL) stays with blob storage.
//
// On the shared Azure port these paths can also name a blob: with a
// container-first or virtual-host blob URL, a GET of a blob literally named
// ".well-known/openid-configuration" or "discovery/keys" gets this document
// instead. Real Azure serves login and blob storage on different hosts. Only GET
// is claimed, so writes to such a blob still reach blob storage (and go through
// the auth gate under EnforceAuth).
func (*OpenIDHandler) Matches(r *http.Request) bool {
	return r.Method == http.MethodGet && isOpenIDPath(r.URL.Path)
}

// ServeHTTP writes the discovery document or the (empty) key set.
func (*OpenIDHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path

	if _, ok := tenantBefore(p, keysSuffixV2); ok {
		writeJSON(w, http.StatusOK, keySet{Keys: []struct{}{}})

		return
	}

	if _, ok := tenantBefore(p, keysSuffixV1); ok {
		writeJSON(w, http.StatusOK, keySet{Keys: []struct{}{}})

		return
	}

	if tenant, ok := tenantBefore(p, oidcConfigSuffixV2); ok {
		writeJSON(w, http.StatusOK, openIDDocument(baseURL(r), tenant, true))

		return
	}

	tenant, _ := tenantBefore(p, oidcConfigSuffixV1)
	writeJSON(w, http.StatusOK, openIDDocument(baseURL(r), tenant, false))
}

// isOpenIDPath reports whether p is a discovery document or keys path.
func isOpenIDPath(p string) bool {
	for _, suffix := range []string{oidcConfigSuffixV2, oidcConfigSuffixV1} {
		if _, ok := tenantBefore(p, suffix); ok {
			return true
		}
	}

	for _, suffix := range []string{keysSuffixV2, keysSuffixV1} {
		if tenant, ok := tenantBefore(p, suffix); ok && (guidPattern.MatchString(tenant) || isMultiTenant(tenant)) {
			return true
		}
	}

	return false
}

// tenantBefore returns the tenant when p is exactly /{tenant}{suffix} with one
// non-empty tenant segment.
func tenantBefore(p, suffix string) (string, bool) {
	if !strings.HasPrefix(p, "/") || !strings.HasSuffix(p, suffix) {
		return "", false
	}

	tenant := strings.TrimSuffix(p[1:], suffix)
	if tenant == "" || strings.Contains(tenant, "/") {
		return "", false
	}

	return tenant, true
}

// isMultiTenant reports whether tenant is one of Entra's multi-tenant names.
func isMultiTenant(tenant string) bool {
	switch strings.ToLower(tenant) {
	case "common", "organizations", "consumers":
		return true
	default:
		return false
	}
}

// openIDDocument builds the v2 (or v1) discovery document for tenant, with the
// fields Entra returns. The v1 issuer is sts.windows.net, the issuer the token
// handler writes into its tokens.
func openIDDocument(base, tenant string, v2 bool) oidcDocument {
	root := base + "/" + tenant

	issuerTenant := tenant
	if isMultiTenant(tenant) {
		issuerTenant = multiTenantIssuer
	}

	doc := oidcDocument{
		TokenEndpointAuthMethods: []string{"client_secret_post", "private_key_jwt", "client_secret_basic"},
		ResponseModes:            []string{"query", "fragment", "form_post"},
		SubjectTypes:             []string{"pairwise"},
		IDTokenSigningAlgs:       []string{"RS256"},
		ResponseTypes:            []string{"code", "id_token", "code id_token", "token id_token", "token"},
		HTTPLogoutSupported:      true,
		FrontchannelLogout:       true,
		TenantRegionScope:        "NA",
		CloudInstanceName:        "microsoftonline.com",
		CloudGraphHostName:       "graph.windows.net",
		MSGraphHost:              "graph.microsoft.com",
		RBACURL:                  "https://pas.windows.net",
	}

	if v2 {
		doc.Issuer = base + "/" + issuerTenant + "/v2.0"
		doc.AuthorizationEndpoint = root + "/oauth2/v2.0/authorize"
		doc.TokenEndpoint = root + tokenSuffixV2
		doc.DeviceAuthorizationEndpoint = root + "/oauth2/v2.0/devicecode"
		doc.EndSessionEndpoint = root + "/oauth2/v2.0/logout"
		doc.JWKSURI = root + keysSuffixV2
		doc.Scopes = []string{"openid", "profile", "email", "offline_access"}

		return doc
	}

	doc.Issuer = "https://sts.windows.net/" + issuerTenant + "/"
	doc.AuthorizationEndpoint = root + "/oauth2/authorize"
	doc.TokenEndpoint = root + tokenSuffixV1
	doc.DeviceAuthorizationEndpoint = root + "/oauth2/devicecode"
	doc.EndSessionEndpoint = root + "/oauth2/logout"
	doc.JWKSURI = root + keysSuffixV1
	doc.Scopes = []string{"openid"}

	return doc
}

// oidcDocument is the OpenID Connect discovery document, with Entra's field
// names. MSAL needs authorization_endpoint and token_endpoint; the rest is
// filled so a client that reads them gets Entra-shaped values.
type oidcDocument struct {
	TokenEndpoint               string   `json:"token_endpoint"`
	TokenEndpointAuthMethods    []string `json:"token_endpoint_auth_methods_supported"`
	JWKSURI                     string   `json:"jwks_uri"`
	ResponseModes               []string `json:"response_modes_supported"`
	SubjectTypes                []string `json:"subject_types_supported"`
	IDTokenSigningAlgs          []string `json:"id_token_signing_alg_values_supported"`
	ResponseTypes               []string `json:"response_types_supported"`
	Scopes                      []string `json:"scopes_supported"`
	Issuer                      string   `json:"issuer"`
	AuthorizationEndpoint       string   `json:"authorization_endpoint"`
	DeviceAuthorizationEndpoint string   `json:"device_authorization_endpoint"`
	HTTPLogoutSupported         bool     `json:"http_logout_supported"`
	FrontchannelLogout          bool     `json:"frontchannel_logout_supported"`
	EndSessionEndpoint          string   `json:"end_session_endpoint"`
	TenantRegionScope           string   `json:"tenant_region_scope"`
	CloudInstanceName           string   `json:"cloud_instance_name"`
	CloudGraphHostName          string   `json:"cloud_graph_host_name"`
	MSGraphHost                 string   `json:"msgraph_host"`
	RBACURL                     string   `json:"rbac_url"`
}

// keySet is a JWKS document. CloudEmu tokens carry a placeholder signature
// (see signedJWT), so there is no real key to publish and the set is empty.
type keySet struct {
	Keys []struct{} `json:"keys"`
}
