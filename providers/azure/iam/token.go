package iam

import "github.com/stackshy/cloudemu/v2/services/iam/driver"

// Compile-time check that Mock issues the Entra ID tokens the token endpoint
// serves and the auth gate verifies.
var _ driver.AzureTokens = (*Mock)(nil)

// IssueToken mints an Entra ID access token for g on the provider's clock.
//
//cloudemu:nointercept the Entra sign-in every client makes before its calls; no Azure operation
func (m *Mock) IssueToken(g driver.AzureTokenGrant) driver.AzureAccessToken {
	return m.tokens.IssueToken(g)
}

// CheckGrantType reports whether grantType is accepted by the token endpoint.
//
//cloudemu:nointercept the Entra sign-in grant_type check before issuing a token; no Azure operation
func (m *Mock) CheckGrantType(grantType string) error {
	return m.tokens.CheckGrantType(grantType)
}

// VerifyToken checks a bearer token sent to ownHost: structure, audience,
// expiry on the provider's clock and a principal claim.
//
//cloudemu:nointercept the auth gate's check before the intercepted call; no Azure operation
func (m *Mock) VerifyToken(token, ownHost string) (driver.AzureTokenPrincipal, error) {
	return m.tokens.VerifyToken(token, ownHost)
}

// VerifyTokenFor is VerifyToken for a service that takes only tokens for one
// application.
//
//cloudemu:nointercept the auth gate's check before the intercepted call; no Azure operation
func (m *Mock) VerifyTokenFor(token, application string) (driver.AzureTokenPrincipal, error) {
	return m.tokens.VerifyTokenFor(token, application)
}
