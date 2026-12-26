package scope_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/services/scope"
)

func TestVisibleIn(t *testing.T) {
	owner := scope.Scope{Subscription: "Sub", ResourceGroup: "rg1"}

	for name, tc := range map[string]struct {
		owner, filter scope.Scope
		want          bool
	}{
		"same":            {owner, owner, true},
		"other case":      {owner, scope.Scope{Subscription: "sub", ResourceGroup: "RG1"}, true},
		"other group":     {owner, scope.Scope{Subscription: "sub", ResourceGroup: "rg10"}, false},
		"other sub":       {owner, scope.Scope{Subscription: "x", ResourceGroup: "rg1"}, false},
		"subscription":    {owner, scope.Scope{Subscription: "sub"}, true},
		"wrong sub list":  {owner, scope.Scope{Subscription: "x"}, false},
		"unscoped owner":  {scope.Scope{}, owner, true},
		"unscoped filter": {owner, scope.Scope{}, true},
	} {
		if got := tc.owner.VisibleIn(tc.filter); got != tc.want {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}
