package driver

import "context"

// PasswordConfig is a GetRandomPassword request of AWS Secrets Manager.
type PasswordConfig struct {
	Length                  int64 // 0 means the default
	ExcludeCharacters       string
	ExcludeNumbers          bool
	ExcludePunctuation      bool
	ExcludeUppercase        bool
	ExcludeLowercase        bool
	IncludeSpace            bool
	RequireEachIncludedType bool
}

// PasswordGenerator is an OPTIONAL capability, discovered by type assertion: it
// makes the random passwords of AWS Secrets Manager.
type PasswordGenerator interface {
	GetRandomPassword(ctx context.Context, cfg PasswordConfig) (string, error)
}

// PolicyFinding is one reason a resource policy does not pass validation.
type PolicyFinding struct {
	CheckName string
	Message   string
}

// PolicyChecker is an OPTIONAL capability, discovered by type assertion: the
// checks AWS Secrets Manager runs on a resource policy.
type PolicyChecker interface {
	// PutResourcePolicyBlockingPublic is PutResourcePolicy with
	// BlockPublicPolicy: a policy that grants broad access is refused.
	PutResourcePolicyBlockingPublic(ctx context.Context, name, policy string) (*SecretInfo, error)
	// ValidateResourcePolicy returns what is wrong with policy, nothing when it
	// passes.
	ValidateResourcePolicy(ctx context.Context, policy string) ([]PolicyFinding, error)
}
