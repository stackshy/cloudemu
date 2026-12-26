package vpc

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

func TestGCPFirewallInsertRules(t *testing.T) {
	const actions = "Invalid value for field 'resource.allowed': ''. Exactly one of allowed or denied must be specified."

	priority := func(p int) *int { return &p }
	tcp := func(ports ...string) []driver.GCPFirewallRule {
		return []driver.GCPFirewallRule{{IPProtocol: "tcp", Ports: ports}}
	}

	for name, tc := range map[string]struct {
		spec driver.GCPFirewallSpec
		want string
	}{
		"valid": {spec: driver.GCPFirewallSpec{
			Name: "f1", Direction: "EGRESS", Priority: priority(0), DestinationRanges: []string{"::/0"}, Denied: tcp("80-90"),
		}},
		"name": {want: "name required"},
		"direction first": {
			spec: driver.GCPFirewallSpec{Name: "f1", Direction: "UP", Priority: priority(-1)},
			want: "Invalid value for field 'resource.direction': 'UP'. Must be INGRESS or EGRESS.",
		},
		"priority": {
			spec: driver.GCPFirewallSpec{Name: "f1", Priority: priority(65536)},
			want: "Invalid value for field 'resource.priority': '65536'. Must be between 0 and 65535.",
		},
		"source": {
			spec: driver.GCPFirewallSpec{Name: "f1", SourceRanges: []string{"10.0.0.0/8", "x"}},
			want: "Invalid value for field 'resource.sourceRanges[1]': 'x'. Must be a CIDR range.",
		},
		"destination": {
			spec: driver.GCPFirewallSpec{Name: "f1", DestinationRanges: []string{"x"}},
			want: "Invalid value for field 'resource.destinationRanges[0]': 'x'. Must be a CIDR range.",
		},
		"port": {
			spec: driver.GCPFirewallSpec{Name: "f1", Denied: tcp("22", "90-80")},
			want: "Invalid value for field 'resource.denied[0].ports[1]': '90-80'. " +
				"Must be a port number between 0 and 65535 or a range of them.",
		},
		"no action":    {spec: driver.GCPFirewallSpec{Name: "f1"}, want: actions},
		"both actions": {spec: driver.GCPFirewallSpec{Name: "f1", Allowed: tcp("1"), Denied: tcp("2")}, want: actions},
	} {
		t.Run(name, func(t *testing.T) {
			wantRefusal(t, newTestMock().CheckGCPFirewallInsert(context.Background(), &tc.spec), tc.want)
		})
	}
}

func TestGCPFirewallChangeRules(t *testing.T) {
	const network, direction = "The network of a firewall rule cannot be changed.", "The direction of a firewall rule cannot be changed."

	cur := &driver.GCPFirewallSpec{Network: "global/networks/n1"}

	for name, tc := range map[string]struct {
		spec driver.GCPFirewallSpec
		want string
	}{
		"nothing":        {},
		"same network":   {spec: driver.GCPFirewallSpec{Network: "https://h/compute/v1/projects/p/global/networks/n1"}},
		"same direction": {spec: driver.GCPFirewallSpec{Direction: "INGRESS"}}, // cur has the default one
		"other network": {
			spec: driver.GCPFirewallSpec{Network: "global/networks/n2", Direction: "EGRESS"},
			want: "Invalid value for field 'resource.network': 'global/networks/n2'. " + network,
		},
		"other project": {
			spec: driver.GCPFirewallSpec{Network: "projects/q/global/networks/n1"},
			want: "Invalid value for field 'resource.network': 'projects/q/global/networks/n1'. " + network,
		},
		"other direction": {
			spec: driver.GCPFirewallSpec{Direction: "EGRESS"},
			want: "Invalid value for field 'resource.direction': 'EGRESS'. " + direction,
		},
	} {
		t.Run(name, func(t *testing.T) {
			wantRefusal(t, newTestMock().CheckGCPFirewallChange(context.Background(), "p", cur, &tc.spec), tc.want)
		})
	}
}

func TestGCPFirewallDefaults(t *testing.T) {
	m, zero := newTestMock(), 0

	got := m.GCPFirewallDefaults(context.Background(), &driver.GCPFirewallSpec{})
	if got.Network != "global/networks/default" || got.Direction != "INGRESS" || *got.Priority != 1000 {
		t.Errorf("defaults = %+v (priority %d)", got, *got.Priority)
	}

	got = m.GCPFirewallDefaults(context.Background(), &driver.GCPFirewallSpec{Network: "n", Direction: "EGRESS", Priority: &zero})
	if got.Network != "n" || got.Direction != "EGRESS" || *got.Priority != 0 {
		t.Errorf("defaults replaced set fields: %+v (priority %d)", got, *got.Priority)
	}
}
