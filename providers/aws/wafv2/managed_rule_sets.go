package wafv2

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/wafv2/driver"
)

var _ driver.ManagedRuleSets = (*Mock)(nil)

// GetManagedRuleSet implements driver.ManagedRuleSets.
func (*Mock) GetManagedRuleSet(_ context.Context, _, name, _ string) error {
	return managedRuleSetNotFound(name)
}

// PutManagedRuleSetVersions implements driver.ManagedRuleSets.
func (*Mock) PutManagedRuleSetVersions(_ context.Context, _, name, _ string) error {
	return managedRuleSetNotFound(name)
}

// UpdateManagedRuleSetVersionExpiryDate implements driver.ManagedRuleSets.
func (*Mock) UpdateManagedRuleSetVersionExpiryDate(_ context.Context, _, name, _ string) error {
	return managedRuleSetNotFound(name)
}

func managedRuleSetNotFound(name string) error {
	return nonexistent("managed rule set %q not found", name)
}
