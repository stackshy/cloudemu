package iam

import "github.com/stackshy/cloudemu/v2/services/iam/driver"

// Compile-time check that Mock issues the Entra ID tokens the token endpoint
// serves and the auth gate verifies.
var _ driver.AzureTokens = (*Mock)(nil)

// IssueToken mints an Entra ID access token for g on the provider's clock.
func (m *Mock) IssueToken(g driver.AzureTokenGrant) driver.AzureAccessToken {
	return m.tokens.IssueToken(g)
}

// VerifyToken checks a bearer token sent to ownHost: structure, audience,
// expiry on the provider's clock and a principal claim.
func (m *Mock) VerifyToken(token, ownHost string) (driver.AzureTokenPrincipal, error) {
	return m.tokens.VerifyToken(token, ownHost)
}
