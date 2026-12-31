package driver

import "context"

// LifecycleResource names a resource and the type of the policies asked for.
type LifecycleResource struct {
	Type     string
	Resource string
}

// TypedLifecyclePolicies is an OPTIONAL capability, discovered by type assertion:
// BatchGetEffectiveLifecyclePolicy for resources with a policy type each.
type TypedLifecyclePolicies interface {
	EffectiveLifecyclePolicies(ctx context.Context, resources []LifecycleResource) (
		details []EffectiveLifecyclePolicy, errs []EffectiveLifecyclePolicyError, err error)
}
