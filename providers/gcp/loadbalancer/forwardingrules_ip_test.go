package loadbalancer

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// TestRulesSharingAnIPNeedDistinctPorts puts rules on one shared address. Two
// rules may share it unless they take the same protocol and an overlapping
// port, and a refused rule leaves nothing on the address.
func TestRulesSharingAnIPNeedDistinctPorts(t *testing.T) {
	ctx := context.Background()
	m, network, _, subnet := newHookedLB(t)

	const vip = "10.1.0.50"

	body, _ := json.Marshal(map[string]string{
		"name": "vip", "addressType": "INTERNAL", "subnetwork": subnet, "address": vip, "purpose": "SHARED_LOADBALANCER_VIP",
	})
	if err := network.InsertGCPAddress(ctx, netdriver.GCPAddress{Project: "p1", Scope: "us-central1", Name: "vip", Body: body}); err != nil {
		t.Fatal(err)
	}

	rule := func(name string, tags map[string]string) error {
		cfg := internalRule(name, subnet, vip)
		for k, v := range tags {
			cfg.Tags[k] = v
		}

		_, err := m.CreateLoadBalancer(ctx, cfg)

		return err
	}

	for _, tt := range []struct {
		name string
		tags map[string]string
		ok   bool
	}{
		{"tcp-web", map[string]string{driver.GCPRuleProtocolTag: "TCP", driver.GCPRulePortsTag: `["80","443"]`}, true},
		{"tcp-range", map[string]string{driver.GCPRuleProtocolTag: "TCP", driver.GCPRulePortRangeTag: "8000-8010"}, true},
		{"tcp-443", map[string]string{driver.GCPRuleProtocolTag: "TCP", driver.GCPRulePortsTag: `["443"]`}, false},
		{"tcp-in-range", map[string]string{driver.GCPRuleProtocolTag: "TCP", driver.GCPRulePortsTag: `["8005"]`}, false},
		{"tcp-all", map[string]string{driver.GCPRuleProtocolTag: "TCP"}, false},
		{"tcp-8080", map[string]string{driver.GCPRuleProtocolTag: "TCP", driver.GCPRulePortsTag: `["8080"]`}, true},
		{"udp-443", map[string]string{driver.GCPRuleProtocolTag: "UDP", driver.GCPRulePortsTag: `["443"]`}, true},
		{"l3", map[string]string{driver.GCPRuleProtocolTag: "L3_DEFAULT"}, true},
		{"default-protocol-80", map[string]string{driver.GCPRulePortsTag: `["80"]`}, false},
	} {
		if err := rule(tt.name, tt.tags); tt.ok && err != nil || !tt.ok && !cerrors.IsInvalidArgument(err) {
			t.Errorf("%s: err %v, want accepted: %v", tt.name, err, tt.ok)
		}
	}

	addr, err := network.GetGCPAddress(ctx, "p1", "us-central1", "vip")
	if err != nil {
		t.Fatal(err)
	}

	var got struct {
		Users []string `json:"users"`
	}

	if err := json.Unmarshal(addr.Body, &got); err != nil || len(got.Users) != 5 {
		t.Fatalf("users %v err %v, want the 5 accepted rules", got.Users, err)
	}
}

// TestConcurrentRulesOnOneSharedPort inserts eight rules for one port of a
// shared address at once. One is stored and it alone uses the address.
func TestConcurrentRulesOnOneSharedPort(t *testing.T) {
	ctx := context.Background()
	m, network, _, subnet := newHookedLB(t)

	const vip = "10.1.0.50"

	body, _ := json.Marshal(map[string]string{
		"name": "vip", "addressType": "INTERNAL", "subnetwork": subnet, "address": vip, "purpose": "SHARED_LOADBALANCER_VIP",
	})
	if err := network.InsertGCPAddress(ctx, netdriver.GCPAddress{Project: "p1", Scope: "us-central1", Name: "vip", Body: body}); err != nil {
		t.Fatal(err)
	}

	var (
		wg     sync.WaitGroup
		stored atomic.Int32
	)

	for i := range 8 {
		wg.Go(func() {
			cfg := internalRule(fmt.Sprintf("fr%d", i), subnet, vip)
			cfg.Tags[driver.GCPRulePortsTag] = `["443"]`

			if _, err := m.CreateLoadBalancer(ctx, cfg); err == nil {
				stored.Add(1)
			} else if !cerrors.IsInvalidArgument(err) {
				t.Errorf("refused rule: %v, want InvalidArgument", err)
			}
		})
	}

	wg.Wait()

	addr, err := network.GetGCPAddress(ctx, "p1", "us-central1", "vip")
	if err != nil {
		t.Fatal(err)
	}

	var got struct {
		Users []string `json:"users"`
	}

	if err := json.Unmarshal(addr.Body, &got); err != nil || stored.Load() != 1 || len(got.Users) != 1 {
		t.Fatalf("%d rules stored, address users %v err %v, want one of each", stored.Load(), got.Users, err)
	}
}
