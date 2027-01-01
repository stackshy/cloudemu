package wafv2

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/wafv2/driver"
)

func TestManagedRuleSetsDoNotExist(t *testing.T) {
	m := newMock()

	for name, call := range map[string]func(ctx context.Context, scope, name, id string) error{
		"GetManagedRuleSet":                     m.GetManagedRuleSet,
		"PutManagedRuleSetVersions":             m.PutManagedRuleSetVersions,
		"UpdateManagedRuleSetVersionExpiryDate": m.UpdateManagedRuleSetVersionExpiryDate,
	} {
		err := call(context.Background(), driver.ScopeRegional, "mine", "1")
		if errors.GetCode(err) != errors.NotFound || errors.ReasonOf(err) != driver.ExNonexistentItem {
			t.Errorf("%s: err = %v, want %s", name, err, driver.ExNonexistentItem)
		}
	}
}
