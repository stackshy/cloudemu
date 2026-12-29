package azure

import (
	"context"
	"slices"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/scope"
)

// liveGroups are the resource groups that exist, by "subscription/group".
type liveGroups []string

func (l liveGroups) State(_ context.Context, s scope.Scope) (scope.State, bool) {
	ok := slices.Contains(l, s.Subscription+"/"+s.ResourceGroup)

	return scope.StateActive, ok
}

// TestOrphansNameResourcesWithoutGroup: a resource whose group is missing in its
// subscription is an orphan. One the list files under the default subscription
// is not, when another subscription has the group, and neither is one that no
// service holds in the group the list names.
func TestOrphansNameResourcesWithoutGroup(t *testing.T) {
	const topic = "/providers/Microsoft.EventGrid/topics/t"

	ids := []string{
		"/subscriptions/s1/resourceGroups/a" + topic,
		"/subscriptions/s1/resourceGroups/gone" + topic,
		"/subscriptions/default/resourceGroups/a" + topic,
		"/subscriptions/default/resourceGroups/gone" + topic,
		"/subscriptions/s2/resourceGroups/a" + topic,
		"/subscriptions/s1/providers/Microsoft.Authorization/locks/l",
		"/subscriptions/default/resourceGroups/made-up" + topic,
	}

	o := orphans{
		ids: func(context.Context) ([]string, error) { return ids, nil },
		holds: func(_ context.Context, s scope.Scope) ([]string, error) {
			if s.ResourceGroup == "made-up" {
				return nil, nil
			}

			return []string{"/subscriptions/" + s.Subscription + "/resourceGroups/" + s.ResourceGroup + topic}, nil
		},
		subscription: "default",
		named:        func(group string) bool { return group == "a" },
	}

	if got, want := o.Orphans(t.Context(), liveGroups{"s1/a"}), []string{ids[1], ids[3], ids[4]}; !slices.Equal(got, want) {
		t.Errorf("orphans = %q, want %q", got, want)
	}
}
