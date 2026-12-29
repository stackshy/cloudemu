package driver

import "context"

// TargetRuleFinder is an OPTIONAL capability, discovered by type assertion: AWS
// EventBridge looks up rules by the target they route to.
type TargetRuleFinder interface {
	// ListRuleNamesByTarget returns the names, sorted, of the rules on a bus ("" is
	// the default bus) with targetARN among their targets.
	ListRuleNamesByTarget(ctx context.Context, eventBus, targetARN string) ([]string, error)
}
