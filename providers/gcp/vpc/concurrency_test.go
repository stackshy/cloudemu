package vpc

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// TestConcurrentFirewallRules adds rules and routes from several goroutines
// while others read them. A stored value is never written in place, so the
// race detector must stay quiet and no write may be lost.
func TestConcurrentFirewallRules(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	v, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	if err != nil {
		t.Fatalf("create network: %v", err)
	}

	sg, err := m.CreateSecurityGroup(ctx, driver.SecurityGroupConfig{Name: "race", VPCID: v.ID})
	if err != nil {
		t.Fatalf("create firewall: %v", err)
	}

	rt, err := m.CreateRouteTable(ctx, driver.RouteTableConfig{VPCID: v.ID})
	if err != nil {
		t.Fatalf("create route table: %v", err)
	}

	const workers, iterations = 4, 25

	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(2)

		go func() {
			defer wg.Done()

			for i := range iterations {
				port := 1000 + w*iterations + i
				if err := m.AddIngressRule(ctx, sg.ID, driver.SecurityRule{Protocol: "tcp", FromPort: port, ToPort: port, CIDR: "10.0.0.0/8"}); err != nil {
					t.Errorf("write: %v", err)
					return
				}

				if err := m.CreateRoute(ctx, rt.ID, fmt.Sprintf("10.%d.%d.0/24", w, i), "gw", "gateway"); err != nil {
					t.Errorf("write: %v", err)
					return
				}
			}
		}()

		go func() {
			defer wg.Done()

			for range iterations {
				_, _ = m.DescribeSecurityGroups(ctx, []string{sg.ID})
				_, _ = m.DescribeRouteTables(ctx, []string{rt.ID})
			}
		}()
	}

	wg.Wait()

	groups, err := m.DescribeSecurityGroups(ctx, []string{sg.ID})
	if err != nil || len(groups) != 1 {
		t.Fatalf("firewalls = %v, %v, want one", groups, err)
	}

	if got := len(groups[0].IngressRules); got != workers*iterations {
		t.Fatalf("rules = %d, want %d", got, workers*iterations)
	}

	stored, ok := m.routeTables.Get(rt.ID)
	if !ok {
		t.Fatal("route table is gone")
	}

	if got := len(stored.Routes) - len(rt.Routes); got != workers*iterations {
		t.Fatalf("routes = %d, want %d", got, workers*iterations)
	}
}
