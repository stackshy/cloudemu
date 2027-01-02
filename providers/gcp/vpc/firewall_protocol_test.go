package vpc

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

func TestFirewallProtocols(t *testing.T) {
	ctx := context.Background()
	m, _ := newFirewallMock(t)
	rules := func(p string) []driver.GCPFirewallRule { return []driver.GCPFirewallRule{{Protocol: p}} }

	if _, err := m.InsertGCPFirewall(ctx, &driver.GCPFirewallConfig{Name: "fw", Network: "net", Allowed: rules("tcp")}); err != nil {
		t.Fatal(err)
	}

	for i, p := range []string{"udp", "TCP", "icmp", "esp", "ah", "sctp", "ipip", "all", "0", "58", "255"} {
		if _, err := m.PatchGCPFirewall(ctx, "fw", &driver.GCPFirewallConfig{Allowed: rules(p)}); err != nil {
			t.Errorf("protocol %d %q: %v", i, p, err)
		}
	}

	for _, p := range []string{"", "http", "icmpv6", "-1", "256"} {
		_, err := m.PatchGCPFirewall(ctx, "fw", &driver.GCPFirewallConfig{Allowed: rules(p)})
		if !cerrors.IsInvalidArgument(err) {
			t.Errorf("allowed %q: %v, want InvalidArgument", p, err)
		}

		_, err = m.InsertGCPFirewall(ctx, &driver.GCPFirewallConfig{Name: "no", Network: "net", Denied: rules(p)})
		if !cerrors.IsInvalidArgument(err) {
			t.Errorf("denied %q: %v, want InvalidArgument", p, err)
		}
	}

	if f, err := m.GetGCPFirewall(ctx, "fw"); err != nil || f.Allowed[0].Protocol != "255" {
		t.Errorf("after refused patches: %+v (%v), want protocol 255", f, err)
	}
}
