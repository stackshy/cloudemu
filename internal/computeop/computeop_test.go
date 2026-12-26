package computeop

import (
	"strings"
	"testing"
	"time"

	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

func TestDescribe(t *testing.T) {
	now := time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC)
	disk := Change{Project: "p", Scope: "zones/us-central1-a", Collection: "disks", Name: "d", TargetID: "7", Type: "insert"}

	for name, tc := range map[string]struct {
		request *Change
		change  Change
		want    opdriver.Start // Name is the prefix of the operation's name
		none    bool
	}{
		"library call": {
			change: disk,
			want: opdriver.Start{
				Name: "projects/p/zones/us-central1-a/operations/operation-1748779200000-", Parent: "projects/p/zones/us-central1-a",
				Type: "insert", Target: "projects/p/zones/us-central1-a/disks/d", TargetID: "7",
			},
		},
		"request names the target and the verb": {
			request: &Change{Project: "p", Scope: "zones/z", Collection: "disks", Name: "web", Type: "resize"},
			change:  Change{Collection: "disks", TargetID: "7", Type: "patch"},
			want: opdriver.Start{
				Name: "projects/p/zones/z/operations/operation-", Parent: "projects/p/zones/z",
				Type: "resize", Target: "projects/p/zones/z/disks/web", TargetID: "7",
			},
		},
		"insert takes the name from the provider": {
			request: &Change{Project: "p", Scope: "zones/z", Collection: "disks", Type: "insert"},
			change:  disk,
			want: opdriver.Start{
				Name: "projects/p/zones/z/operations/operation-", Parent: "projects/p/zones/z",
				Type: "insert", Target: "projects/p/zones/z/disks/d", TargetID: "7",
			},
		},
		"request on another collection keeps its own target": {
			request: &Change{Project: "p", Scope: ScopeGlobal, Collection: "routes", Name: "r", Type: "delete"},
			change:  Change{Project: "p", Scope: ScopeGlobal, Collection: "networks", Name: "n", TargetID: "7", Type: "patch"},
			want: opdriver.Start{
				Name: "projects/p/global/operations/operation-", Parent: "projects/p/global",
				Type: "delete", Target: "projects/p/global/routes/r",
			},
		},
		"resource made on the way to an insert": {
			request: &Change{Project: "p", Scope: ScopeGlobal, Collection: "firewalls", Type: "insert"},
			change:  Change{Project: "p", Scope: ScopeGlobal, Collection: "networks", Name: "n", Type: "insert"},
			none:    true,
		},
		"library delete by provider id": {change: Change{Collection: "disks", TargetID: "7", Type: "delete"}, none: true},
		"organization policy": {
			change: Change{Scope: ScopeOrganization, Collection: "firewallPolicies", Name: "9", Type: "patch", NamePrefix: "org-1-"},
			want: opdriver.Start{
				Name: "locations/global/operations/org-1-operation-", Parent: "locations/global",
				Type: "patch", Target: "locations/global/firewallPolicies/9",
			},
		},
		"project": {
			change: Change{Project: "p", Scope: ScopeGlobal, Collection: CollectionProjects, Name: "p", Type: "setDefaultNetworkTier"},
			want: opdriver.Start{
				Name: "projects/p/global/operations/operation-", Parent: "projects/p/global",
				Type: "setDefaultNetworkTier", Target: "projects/p",
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			if tc.request != nil {
				ctx = WithRequest(ctx, *tc.request)
			}

			got, ok := Describe(ctx, now, tc.change)
			if tc.none {
				if ok {
					t.Fatalf("Describe = %+v, want no operation", got)
				}

				return
			}

			if !ok || !strings.HasPrefix(got.Name, tc.want.Name) || got.Kind != opdriver.KindCompute || got.Service != Service {
				t.Errorf("Describe = %+v, %v; want name %s*", got, ok, tc.want.Name)
			}

			if got.Parent != tc.want.Parent || got.Type != tc.want.Type || got.Target != tc.want.Target || got.TargetID != tc.want.TargetID {
				t.Errorf("Describe = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestScopeOf(t *testing.T) {
	for in, want := range map[string]string{
		"": ScopeGlobal, "global": ScopeGlobal, "us-central1": "regions/us-central1", "us-central1-a": "zones/us-central1-a",
		"northamerica-northeast2-b": "zones/northamerica-northeast2-b",
	} {
		if got := ScopeOf(in); got != want {
			t.Errorf("ScopeOf(%q) = %q, want %q", in, got, want)
		}
	}
}
