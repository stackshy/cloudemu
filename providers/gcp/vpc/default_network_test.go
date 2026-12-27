package vpc_test

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/gcp"
	"github.com/stackshy/cloudemu/v2/providers/gcp/vpc"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
	crmdriver "github.com/stackshy/cloudemu/v2/services/resourcemanager/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// ruleRanges returns "priority source" of each firewall rule of project.
func ruleRanges(t *testing.T, m *vpc.Mock, project string) map[string]string {
	t.Helper()

	rules, err := m.DescribeSecurityGroups(scope.WithProject(context.Background(), project), nil)
	if err != nil {
		t.Fatal(err)
	}

	out := map[string]string{}

	for i := range rules {
		var spec struct {
			Priority     int      `json:"priority"`
			SourceRanges []string `json:"sourceRanges"`
		}
		if err := json.Unmarshal([]byte(rules[i].Tags["cloudemu:gcpFwSpec"]), &spec); err != nil {
			t.Fatal(err)
		}

		out[rules[i].Name] = fmt.Sprint(spec.Priority, spec.SourceRanges)
	}

	return out
}

func networkCount(t *testing.T, m *vpc.Mock, project string) (networks, subnets int) {
	t.Helper()

	ctx := scope.WithProject(context.Background(), project)

	vpcs, err := m.DescribeVPCs(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}

	subs, err := m.DescribeSubnets(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}

	return len(vpcs), len(subs)
}

// TestDefaultNetworkOfProjects gives the projects that exist from the start and
// a created one the documented default network, and an image project none.
func TestDefaultNetworkOfProjects(t *testing.T) {
	p := gcp.New(config.WithProjectID("own"), config.WithGCPProjects("extra"))

	if _, err := p.ResourceManager.CreateProject(context.Background(), &crmdriver.CreateProjectInput{ID: "created"}); err != nil {
		t.Fatal(err)
	}

	want := map[string]string{
		"default-allow-internal": "65534 [10.128.0.0/9]",
		"default-allow-ssh":      "65534 [0.0.0.0/0]",
		"default-allow-rdp":      "65534 [0.0.0.0/0]",
		"default-allow-icmp":     "65534 [0.0.0.0/0]",
	}

	for _, project := range []string{"own", "extra", "created"} {
		if got := ruleRanges(t, p.VPC.Mock, project); !maps.Equal(got, want) {
			t.Errorf("%s: rules %v, want %v", project, got, want)
		}

		if networks, subnets := networkCount(t, p.VPC.Mock, project); networks != 1 || subnets < 40 {
			t.Errorf("%s: %d networks and %d subnetworks", project, networks, subnets)
		}
	}

	for _, project := range []string{"debian-cloud", "windows-cloud"} {
		if networks, subnets := networkCount(t, p.VPC.Mock, project); networks+subnets != 0 {
			t.Errorf("%s: %d networks and %d subnetworks, want none", project, networks, subnets)
		}
	}
}

// TestDefaultNetworkRestore restores into a provider that made its own default
// network: the snapshot's replaces it, and a deleted one stays deleted.
func TestDefaultNetworkRestore(t *testing.T) {
	ctx := context.Background()
	opts := config.NewOptions(config.WithProjectID("own"))

	src := vpc.New(opts)
	src.CreateDefaultNetwork(ctx, "own")
	src.CreateDefaultNetwork(ctx, "gone")

	before, err := src.DescribeVPCs(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}

	deleteDefault(t, src, "gone")

	saved, err := snapshottest.Take(ctx, src, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	dst := vpc.New(opts)
	for _, project := range []string{"own", "gone", "new"} {
		dst.CreateDefaultNetwork(ctx, project)
	}

	if err := dst.Restore(ctx, saved); err != nil {
		t.Fatal(err)
	}

	after, err := dst.DescribeVPCs(ctx, nil)
	if err != nil || len(after) != 1 || after[0].ID != before[0].ID {
		t.Fatalf("networks after the restore %v (%v), want only %s", after, err, before[0].ID)
	}

	for project, want := range map[string]int{"own": 1, "gone": 0, "new": 1} {
		dst.CreateDefaultNetwork(ctx, project)

		if networks, _ := networkCount(t, dst, project); networks != want {
			t.Errorf("%s: %d networks, want %d", project, networks, want)
		}

		if rules := ruleRanges(t, dst, project); len(rules) != want*4 {
			t.Errorf("%s: rules %v, want %d", project, rules, want*4)
		}
	}
}

func deleteDefault(t *testing.T, m *vpc.Mock, project string) {
	t.Helper()

	ctx := scope.WithProject(context.Background(), project)

	rules, err := m.DescribeSecurityGroups(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}

	for i := range rules {
		if err := m.DeleteSecurityGroup(ctx, rules[i].ID); err != nil {
			t.Fatal(err)
		}
	}

	vpcs, err := m.DescribeVPCs(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}

	for i := range vpcs {
		if vpcs[i].Tags[driver.GCPNetworkNameTag] == driver.GCPDefaultNetwork {
			if err := m.DeleteVPC(ctx, vpcs[i].ID); err != nil {
				t.Fatal(err)
			}
		}
	}
}
