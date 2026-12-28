package sql

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func subnetIn(rg string) string {
	return "/subscriptions/s1/resourceGroups/" + rg + "/providers/Microsoft.Network/virtualNetworks/v/subnets/mi"
}

func TestPurgeResourceGroupManagedInstances(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	for _, c := range []struct{ name, sub, rg string }{
		{"mi-gone", "s1", "RG1"}, {"mi-rg10", "s1", "rg10"}, {"mi-other-sub", "s2", "rg1"},
	} {
		_, err := m.CreateManagedInstance(ctx, rdsdriver.ManagedInstanceConfig{
			Name: c.name, SubnetID: subnetIn(c.rg), Scope: scope.Scope{Subscription: c.sub, ResourceGroup: c.rg},
		})
		requireNoError(t, err)
	}

	_, err := m.CreateManagedDatabase(ctx, rdsdriver.ManagedDatabaseConfig{Instance: "mi-gone", Name: "db1"})
	requireNoError(t, err)

	requireNoError(t, m.Purge(ctx, scope.Scope{Subscription: "S1", ResourceGroup: "rg1"}))

	tests := []struct {
		name string
		want bool
	}{
		{"mi-gone", false}, {"mi-rg10", true}, {"mi-other-sub", true},
	}

	for _, tc := range tests {
		_, err := m.GetManagedInstance(ctx, tc.name)
		if got := err == nil; got != tc.want {
			t.Errorf("%s exists = %v, want %v", tc.name, got, tc.want)
		}
	}

	if _, err := m.GetManagedDatabase(ctx, "mi-gone", "db1"); err == nil {
		t.Error("managed database of a purged instance survived")
	}
}

// A restored managed instance keeps its scope, so deleting its resource group
// still takes it.
func TestPurgeRestoredManagedInstance(t *testing.T) {
	ctx := context.Background()
	src := newTestMock()
	in := scope.Scope{Subscription: "s1", ResourceGroup: "rg1"}

	_, err := src.CreateManagedInstance(ctx, rdsdriver.ManagedInstanceConfig{Name: "mi", SubnetID: subnetIn("rg1"), Scope: in})
	requireNoError(t, err)

	seg, err := snapshottest.Take(ctx, src, snapshot.Options{})
	requireNoError(t, err)

	dst := newTestMock()
	requireNoError(t, dst.Restore(ctx, seg))

	mi, err := dst.GetManagedInstance(ctx, "mi")
	requireNoError(t, err)
	assertEqual(t, in, mi.Scope)

	requireNoError(t, dst.Purge(ctx, in))

	if _, err := dst.GetManagedInstance(ctx, "mi"); err == nil {
		t.Error("restored instance survived its group's purge")
	}
}
