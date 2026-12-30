package loadbalancer

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/gcp/vpc"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// hookedIPs runs a hook once, right after a lease or right before a release,
// to place another call in the middle of a rule insert or delete.
type hookedIPs struct {
	netdriver.SubnetIPs
	reserved, releasing func()
}

func (h *hookedIPs) ReserveSubnetIP(ctx context.Context, subnet, want, holder string) (string, error) {
	ip, err := h.SubnetIPs.ReserveSubnetIP(ctx, subnet, want, holder)
	runOnce(&h.reserved)

	return ip, err
}

func (h *hookedIPs) ReleaseSubnetIP(ctx context.Context, subnet, ip, holder string) {
	runOnce(&h.releasing)
	h.SubnetIPs.ReleaseSubnetIP(ctx, subnet, ip, holder)
}

func runOnce(fn *func()) {
	if f := *fn; f != nil {
		*fn = nil

		f()
	}
}

func newHookedLB(t *testing.T) (m *Mock, network *vpc.Mock, ips *hookedIPs, subnet string) {
	t.Helper()

	ctx := context.Background()
	opts := config.NewOptions(config.WithRegion("us-central1"), config.WithProjectID("p1"))
	network = vpc.New(opts)

	v, err := network.CreateVPC(ctx, netdriver.VPCConfig{CIDRBlock: "10.0.0.0/8"})
	if err != nil {
		t.Fatal(err)
	}

	s, err := network.CreateSubnet(ctx, netdriver.SubnetConfig{VPCID: v.ID, CIDRBlock: "10.1.0.0/24", AvailabilityZone: "us-central1"})
	if err != nil {
		t.Fatal(err)
	}

	ips = &hookedIPs{SubnetIPs: network}
	m = New(opts)
	m.SetSubnetIPs(ips)

	return m, network, ips, s.ID
}

func internalRule(name, subnet, ip string) driver.LBConfig {
	return driver.LBConfig{Name: name, Type: "network", Tags: map[string]string{
		driver.GCPRuleSchemeTag: "INTERNAL", driver.GCPRuleScopeTag: "us-central1", driver.GCPRuleSubnetworkTag: subnet,
		driver.GCPRuleNameTag: name, driver.GCPRuleProjectTag: "p1", driver.GCPRuleIPAddressTag: ip,
	}}
}

// TestInsertSameRuleTwiceLeaksNoLease inserts a forwarding rule while an insert
// of the same name has just leased its IP. One insert wins, the other gets
// AlreadyExists and leaves no lease, so the subnetwork can go after the rule.
func TestInsertSameRuleTwiceLeaksNoLease(t *testing.T) {
	for name, ip := range map[string]string{"first free IP": "", "same explicit IP": "10.1.0.9"} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			m, network, ips, subnet := newHookedLB(t)

			var second error

			ips.reserved = func() { _, second = m.CreateLoadBalancer(ctx, internalRule("fr", subnet, ip)) }

			rule, first := m.CreateLoadBalancer(ctx, internalRule("fr", subnet, ip))
			if first != nil {
				t.Fatal(first)
			}

			if !cerrors.IsAlreadyExists(second) {
				t.Errorf("second insert of the name: err %v, want AlreadyExists", second)
			}

			if err := network.DeleteSubnet(ctx, subnet); !cerrors.IsFailedPrecondition(err) {
				t.Errorf("delete the subnetwork under the rule: err %v, want FailedPrecondition", err)
			}

			if err := m.DeleteLoadBalancer(ctx, rule.ARN); err != nil {
				t.Fatal(err)
			}

			if err := network.DeleteSubnet(ctx, subnet); err != nil {
				t.Fatalf("delete the subnetwork after the rule: %v", err)
			}
		})
	}
}

// TestInsertRuleDuringDeleteKeepsLease inserts a rule again, on its old IP,
// while its delete is about to free that IP. The delete must not free the IP of
// a rule that exists.
func TestInsertRuleDuringDeleteKeepsLease(t *testing.T) {
	ctx := context.Background()
	m, network, ips, subnet := newHookedLB(t)

	rule, err := m.CreateLoadBalancer(ctx, internalRule("fr", subnet, "10.1.0.9"))
	if err != nil {
		t.Fatal(err)
	}

	var again error

	ips.releasing = func() { _, again = m.CreateLoadBalancer(ctx, internalRule("fr", subnet, "10.1.0.9")) }

	if err := m.DeleteLoadBalancer(ctx, rule.ARN); err != nil {
		t.Fatal(err)
	}

	if !cerrors.IsAlreadyExists(again) {
		t.Errorf("insert during the delete: err %v, want AlreadyExists", again)
	}

	if left := m.lbs.Len(); left != 0 {
		_, err := network.ReserveSubnetIP(ctx, subnet, "10.1.0.9", "vm")
		t.Fatalf("%d rules left on 10.1.0.9, whose lease another resource can take: err %v", left, err)
	}
}

// TestSnapshotDuringInsertRestoresUsableRule takes a snapshot while a rule is
// being created. The restored rule is active, so it can still be deleted.
func TestSnapshotDuringInsertRestoresUsableRule(t *testing.T) {
	ctx := context.Background()
	m, _, ips, subnet := newHookedLB(t)

	var (
		data    snapshot.Segment
		snapErr error
	)

	ips.reserved = func() { data, snapErr = snapshottest.Take(ctx, m, snapshot.Options{}) }

	rule, err := m.CreateLoadBalancer(ctx, internalRule("fr", subnet, "10.1.0.9"))
	if err != nil || snapErr != nil {
		t.Fatalf("create: %v, snapshot: %v", err, snapErr)
	}

	restored, _, _, _ := newHookedLB(t)
	if err := restored.Restore(ctx, data); err != nil {
		t.Fatal(err)
	}

	got, err := restored.DescribeLoadBalancers(ctx, []string{rule.ARN})
	if err != nil || len(got) != 1 || got[0].State != "active" {
		t.Fatalf("restored rule: %+v err %v, want one active rule", got, err)
	}

	if err := restored.DeleteLoadBalancer(ctx, rule.ARN); err != nil {
		t.Fatalf("delete the restored rule: %v", err)
	}
}
