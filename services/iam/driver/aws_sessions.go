package driver

import "context"

// SessionSubjects names who a temporary session acts as. A request without a name gets a fixed one, so it still gets
// credentials.
type SessionSubjects interface {
	// AssumedRole returns the role a role ARN names and the session name to use
	// for it.
	AssumedRole(ctx context.Context, roleARN, sessionName string) (role, session string)
	// WebIdentityProvider returns the provider a web identity token is from.
	WebIdentityProvider(ctx context.Context, provider string) string
	// FederatedUser returns the name of a federated user.
	FederatedUser(ctx context.Context, name string) string
}

// AssumeRoleTrust is an OPTIONAL capability, discovered by type assertion: it
// says whether an AWS role exists and trusts the caller.
type AssumeRoleTrust interface {
	EvaluateAssumeRoleTrust(ctx context.Context, roleName, callerPrincipal string) (roleExists, allowed bool)
}
