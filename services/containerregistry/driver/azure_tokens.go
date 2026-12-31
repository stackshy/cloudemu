package driver

import "context"

// AzureTokenHolder is the Entra caller an ACR token acts as.
type AzureTokenHolder struct {
	ObjectID string `json:"oid,omitempty"`
	AppID    string `json:"appid,omitempty"`
	TenantID string `json:"tid,omitempty"`
}

// AzureRegistryTokens issues and checks the tokens of an Azure container registry: a
// client exchanges its Entra token for a refresh token, and that one for
// access tokens. It is an OPTIONAL capability, discovered by type assertion.
type AzureRegistryTokens interface {
	IssueRefreshToken(ctx context.Context, holder AzureTokenHolder) (string, error)
	IssueAccessToken(ctx context.Context, holder AzureTokenHolder) (string, error)
	// VerifyRefreshToken and VerifyAccessToken return who a token acts as. A
	// token the registry did not issue, or an expired one, is a PermissionDenied
	// error.
	VerifyRefreshToken(ctx context.Context, token string) (AzureTokenHolder, error)
	VerifyAccessToken(ctx context.Context, token string) (AzureTokenHolder, error)
}
