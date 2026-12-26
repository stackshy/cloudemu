package vpc

import netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"

// firewallRulesSpec returns the fields of a firewall request that the provider
// checks.
func firewallRulesSpec(req *firewallRequest) *netdriver.GCPFirewallSpec {
	return &netdriver.GCPFirewallSpec{
		Name: req.Name, Network: req.Network, Direction: req.Direction, Priority: req.Priority,
		SourceRanges: req.SourceRanges, DestinationRanges: req.DestinationRanges,
		Allowed: driverFirewallRules(req.Allowed), Denied: driverFirewallRules(req.Denied),
	}
}

// storedRulesSpec returns the fields of a stored firewall spec that the provider
// checks when the rule changes.
func storedRulesSpec(spec *firewallSpec) *netdriver.GCPFirewallSpec {
	return &netdriver.GCPFirewallSpec{
		Network: spec.Network, Direction: spec.Direction,
		Allowed: driverFirewallRules(spec.Allowed), Denied: driverFirewallRules(spec.Denied),
	}
}

// driverFirewallRules converts an allowed or denied list for the provider.
func driverFirewallRules(rules []firewallRule) []netdriver.GCPFirewallRule {
	out := make([]netdriver.GCPFirewallRule, 0, len(rules))
	for _, r := range rules {
		out = append(out, netdriver.GCPFirewallRule(r))
	}

	return out
}
