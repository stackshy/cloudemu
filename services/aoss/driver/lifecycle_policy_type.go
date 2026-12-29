package driver

import "context"

// LifecyclePolicyTypes is an OPTIONAL capability, discovered by type assertion.
// A BatchGetEffectiveLifecyclePolicy request names a policy type for every
// resource, and the operation itself takes only the resources.
type LifecyclePolicyTypes interface {
	CheckLifecyclePolicyType(ctx context.Context, policyType string) error
}
