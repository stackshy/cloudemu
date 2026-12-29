package driver

import "context"

// AccountSummarizer is an OPTIONAL capability, discovered by type assertion: it
// counts the IAM entities of an AWS account and gives their limits.
type AccountSummarizer interface {
	AccountSummary(ctx context.Context) (map[string]int, error)
}

// AccountPasswordPolicies is an OPTIONAL capability, discovered by type
// assertion: the password policy of an AWS account.
type AccountPasswordPolicies interface {
	UpdateAccountPasswordPolicy(ctx context.Context, p PasswordPolicy) error
	GetAccountPasswordPolicy(ctx context.Context) (*PasswordPolicy, error)
	DeleteAccountPasswordPolicy(ctx context.Context) error
}
