package synapse

import (
	"context"
	"net/netip"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/synapse/driver"
)

const firewallRuleType = "Microsoft.Synapse/workspaces/firewallRules"

func firewallRules() childKind[driver.FirewallRule] {
	return childKind[driver.FirewallRule]{
		noun: "firewall rule", segment: "firewallRules",
		in: func(d *workspaceData) map[string]driver.FirewallRule { return d.FirewallRules },
		fresh: func(id, name string) driver.FirewallRule {
			return driver.FirewallRule{ID: id, Name: name, ProvisioningState: provisioningSucceeded}
		},
	}
}

// CreateOrUpdateFirewallRule creates or replaces an IP firewall rule and
// reports whether it created it.
//
//cloudemu:operation arm
func (m *Mock) CreateOrUpdateFirewallRule(
	_ context.Context, ws driver.WorkspaceRef, name string, in driver.FirewallRuleRange,
) (*driver.FirewallRule, bool, error) {
	if err := checkRange(name, in); err != nil {
		return nil, false, err
	}

	created := false

	rule, err := putChild(m, firewallRules(), ws, name, func(r *driver.FirewallRule) {
		// Only a rule made by this call has no range yet.
		created = r.Range == driver.FirewallRuleRange{}
		r.Range = in
	})

	return rule, created, err
}

// GetFirewallRule returns one IP firewall rule.
func (m *Mock) GetFirewallRule(_ context.Context, ws driver.WorkspaceRef, name string) (*driver.FirewallRule, error) {
	return getChild(m, firewallRules(), ws, name)
}

// DeleteFirewallRule deletes an IP firewall rule.
//
//cloudemu:operation arm
func (m *Mock) DeleteFirewallRule(ctx context.Context, ws driver.WorkspaceRef, name string) (_ bool, err error) {
	defer m.Extensions().Deleted(ctx, &err, ws.Subscription, ws.ResourceGroup, firewallRuleType, ws.Name, name)

	return deleteChild(m, firewallRules(), ws, name)
}

// ListFirewallRules returns the IP firewall rules of a workspace, ordered by
// name.
func (m *Mock) ListFirewallRules(_ context.Context, ws driver.WorkspaceRef) ([]driver.FirewallRule, error) {
	return listChildren(m, firewallRules(), ws)
}

// ReplaceAllFirewallRules replaces every IP firewall rule of a workspace in
// one step.
//
//cloudemu:operation arm
func (m *Mock) ReplaceAllFirewallRules(
	ctx context.Context, ws driver.WorkspaceRef, rules map[string]driver.FirewallRuleRange,
) (err error) {
	err = checkRules(rules)
	if err != nil {
		return err
	}

	var dropped []string

	found := m.workspaces.Update(workspaceKey(ws), func(d *workspaceData) *workspaceData {
		dropped = d.replaceFirewallRules(rules)

		return d
	})
	if !found {
		return parentNotFound(ws.Name)
	}

	for _, name := range dropped {
		m.Extensions().Deleted(ctx, &err, ws.Subscription, ws.ResourceGroup, firewallRuleType, ws.Name, name)
	}

	return err
}

// replaceFirewallRules sets the rules and returns the names of those that are
// gone.
func (d *workspaceData) replaceFirewallRules(rules map[string]driver.FirewallRuleRange) (dropped []string) {
	kind, old := firewallRules(), d.FirewallRules
	d.FirewallRules = make(map[string]driver.FirewallRule, len(rules))

	for name, in := range rules {
		key := strings.ToLower(name)

		rule, ok := old[key]
		if !ok {
			rule = kind.fresh(d.Workspace.ID+"/"+kind.segment+"/"+name, name)
		}

		rule.Range = in
		d.FirewallRules[key] = rule
	}

	for key, rule := range old {
		if _, ok := d.FirewallRules[key]; !ok {
			dropped = append(dropped, rule.Name)
		}
	}

	return dropped
}

// checkRules refuses a set with an invalid range, or with two names that differ
// only in case.
func checkRules(rules map[string]driver.FirewallRuleRange) error {
	seen := make(map[string]bool, len(rules))

	for name, in := range rules {
		if err := checkRange(name, in); err != nil {
			return err
		}

		if key := strings.ToLower(name); seen[key] {
			return cerrors.Newf(cerrors.InvalidArgument, "firewall rule %q is given more than once", name)
		}

		seen[strings.ToLower(name)] = true
	}

	return nil
}

// checkRange refuses a range that is not two IPv4 addresses in order.
func checkRange(name string, in driver.FirewallRuleRange) error {
	start, err := ipv4(name, "startIpAddress", in.StartIPAddress)
	if err != nil {
		return err
	}

	end, err := ipv4(name, "endIpAddress", in.EndIPAddress)
	if err != nil {
		return err
	}

	if end.Less(start) {
		return cerrors.Newf(cerrors.InvalidArgument, "firewall rule %q: endIpAddress %s is below startIpAddress %s", name, end, start)
	}

	return nil
}

func ipv4(rule, field, value string) (netip.Addr, error) {
	addr, err := netip.ParseAddr(value)
	if err != nil || !addr.Is4() {
		return netip.Addr{}, cerrors.Newf(cerrors.InvalidArgument, "firewall rule %q: %s must be an IPv4 address, not %q", rule, field, value)
	}

	return addr, nil
}
