package vpc

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func TestDescribeIsScopedToProject(t *testing.T) {
	m := newTestMock()
	bg := context.Background()
	pb := scope.WithProject(bg, "p-b")

	for _, ctx := range []context.Context{bg, pb} {
		v, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
		if err != nil {
			t.Fatal(err)
		}

		if _, err := m.CreateSubnet(ctx, driver.SubnetConfig{VPCID: v.ID, CIDRBlock: "10.0.1.0/24"}); err != nil {
			t.Fatal(err)
		}

		if _, err := m.CreateSecurityGroup(ctx, driver.SecurityGroupConfig{Name: "fw", VPCID: v.ID}); err != nil {
			t.Fatal(err)
		}
	}

	tests := []struct {
		name string
		ctx  context.Context
		want int
	}{
		{"unstamped is the default project", bg, 1},
		{"stamped project", pb, 1},
		{"other project", scope.WithProject(bg, "p-c"), 0},
		{"all projects", scope.AllProjects(bg), 2},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			vpcs, _ := m.DescribeVPCs(tc.ctx, nil)
			subs, _ := m.DescribeSubnets(tc.ctx, nil)
			fws, _ := m.DescribeSecurityGroups(tc.ctx, nil)

			if len(vpcs) != tc.want || len(subs) != tc.want || len(fws) != tc.want {
				t.Fatalf("vpcs=%d subnets=%d firewalls=%d, want %d each", len(vpcs), len(subs), len(fws), tc.want)
			}
		})
	}
}

func TestRestoreKeepsProject(t *testing.T) {
	bg := context.Background()
	src := newTestMock()

	v, err := src.CreateVPC(bg, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := src.CreateSubnet(bg, driver.SubnetConfig{VPCID: v.ID, CIDRBlock: "10.0.1.0/24"}); err != nil {
		t.Fatal(err)
	}

	seg, err := snapshottest.Take(bg, src, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	dst := newTestMock()
	if err := dst.Restore(bg, seg); err != nil {
		t.Fatal(err)
	}

	for project, want := range map[string]int{"test-project": 1, "p-b": 0} {
		ctx := scope.WithProject(bg, project)
		vpcs, _ := dst.DescribeVPCs(ctx, nil)
		subs, _ := dst.DescribeSubnets(ctx, nil)

		if len(vpcs) != want || len(subs) != want {
			t.Errorf("%s: %d networks and %d subnets, want %d each", project, len(vpcs), len(subs), want)
		}
	}
}
