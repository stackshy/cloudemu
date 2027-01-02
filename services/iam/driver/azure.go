package driver

import "time"

// AzureTokenGrant is what an Entra ID token request asks for.
type AzureTokenGrant struct {
	Tenant    string // tid, and the tenant in iss
	AppID     string // appid and azp; empty means the default app
	Audience  string // aud
	GrantType string // OAuth2 grant_type; empty is accepted for compatibility
}

// AzureAccessToken is an issued Entra ID access token and how long it is
// valid.
type AzureAccessToken struct {
	Token    string
	Lifetime time.Duration
}

// AzureTokenPrincipal is the caller a verified Entra ID token names.
type AzureTokenPrincipal struct {
	ObjectID string
	AppID    string
	TenantID string
}

// AzureTokens is an optional capability: Entra ID access tokens on the clock.
// The provider mints and checks them on its clock, so token expiry follows a
// FakeClock or time travel. providers/azure/iam implements it with the issuer
// of providers/azure/aad; the Azure token endpoint issues through it and the
// Azure authenticate stage verifies bearer tokens through it.
type AzureTokens interface {
	// IssueToken mints an access token for g.
	IssueToken(g AzureTokenGrant) AzureAccessToken
	// RequestToken checks g.GrantType and mints an access token for g,
	// returning an unsupported_grant_type error for an unknown grant type.
	RequestToken(g AzureTokenGrant) (AzureAccessToken, error)
	// VerifyToken checks a bearer token sent to ownHost, the request's host.
	// It checks a three-part JWT, an accepted Azure audience, expiry and a
	// principal claim; its error says which check failed.
	VerifyToken(token, ownHost string) (AzureTokenPrincipal, error)
	// VerifyTokenFor is VerifyToken for a service that takes only tokens for
	// one application, such as the AKS server.
	VerifyTokenFor(token, application string) (AzureTokenPrincipal, error)
}
