package driver

import "context"

// ManagedRuleSets is an OPTIONAL capability, discovered by type assertion: the
// rule sets an AWS Marketplace vendor publishes. CloudEmu hosts none, so every
// operation answers that the rule set doesn't exist.
type ManagedRuleSets interface {
	GetManagedRuleSet(ctx context.Context, scope, name, id string) error
	PutManagedRuleSetVersions(ctx context.Context, scope, name, id string) error
	UpdateManagedRuleSetVersionExpiryDate(ctx context.Context, scope, name, id string) error
}
