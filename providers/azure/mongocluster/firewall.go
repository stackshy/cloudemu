package mongocluster

import (
	"context"
	"net/netip"
	"sort"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// FirewallRule is a mongo cluster firewall rule: an inclusive IPv4 range
// allowed to reach the cluster.
type FirewallRule struct {
	Name              string `json:"name"`
	StartIPAddress    string `json:"startIpAddress"`
	EndIPAddress      string `json:"endIpAddress"`
	ProvisioningState string `json:"provisioningState"`
}

// firewallKey is the store key of a rule: the cluster key plus the
// lowercased rule name.
func firewallKey(sub, rg, cluster, name string) string {
	return clusterKey(sub, rg, cluster) + "/firewallrules/" + strings.ToLower(name)
}

func validateFirewallRule(r *FirewallRule) error {
	if r.Name == "" {
		return cerrors.New(cerrors.InvalidArgument, "firewall rule name is required")
	}

	start, err := netip.ParseAddr(r.StartIPAddress)
	if err != nil || !start.Is4() {
		return cerrors.Newf(cerrors.InvalidArgument, "startIpAddress '%s' is not a valid IPv4 address", r.StartIPAddress)
	}

	end, err := netip.ParseAddr(r.EndIPAddress)
	if err != nil || !end.Is4() {
		return cerrors.Newf(cerrors.InvalidArgument, "endIpAddress '%s' is not a valid IPv4 address", r.EndIPAddress)
	}

	if end.Less(start) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"startIpAddress '%s' must not be greater than endIpAddress '%s'", r.StartIPAddress, r.EndIPAddress)
	}

	return nil
}

// CreateOrUpdateFirewallRule stores a rule on an existing cluster, reporting
// whether it was created. A missing cluster is NotFound.
func (m *Mock) CreateOrUpdateFirewallRule(
	_ context.Context, sub, rg, cluster string, rule *FirewallRule,
) (FirewallRule, bool, error) {
	if err := validateFirewallRule(rule); err != nil {
		return FirewallRule{}, false, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.clusters.Get(clusterKey(sub, rg, cluster)); !ok {
		return FirewallRule{}, false, cerrors.Newf(cerrors.NotFound, "mongo cluster %q not found", cluster)
	}

	k := firewallKey(sub, rg, cluster, rule.Name)
	prev, existed := m.firewall[k]

	stored := *rule
	stored.ProvisioningState = stateSucceeded

	if existed {
		stored.Name = prev.Name
	}

	m.firewall[k] = stored

	return stored, !existed, nil
}

// GetFirewallRule returns one rule of a cluster.
func (m *Mock) GetFirewallRule(_ context.Context, sub, rg, cluster, name string) (FirewallRule, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if _, ok := m.clusters.Get(clusterKey(sub, rg, cluster)); !ok {
		return FirewallRule{}, cerrors.Newf(cerrors.NotFound, "mongo cluster %q not found", cluster)
	}

	r, ok := m.firewall[firewallKey(sub, rg, cluster, name)]
	if !ok {
		return FirewallRule{}, cerrors.Newf(cerrors.NotFound, "firewall rule %q not found", name)
	}

	return r, nil
}

// ListFirewallRules returns the rules of a cluster, sorted by name.
func (m *Mock) ListFirewallRules(_ context.Context, sub, rg, cluster string) ([]FirewallRule, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if _, ok := m.clusters.Get(clusterKey(sub, rg, cluster)); !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "mongo cluster %q not found", cluster)
	}

	prefix := clusterKey(sub, rg, cluster) + "/firewallrules/"
	out := make([]FirewallRule, 0)

	for k, r := range m.firewall {
		if strings.HasPrefix(k, prefix) {
			out = append(out, r)
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out, nil
}

// DeleteFirewallRule removes a rule, reporting whether it existed.
func (m *Mock) DeleteFirewallRule(ctx context.Context, sub, rg, cluster, name string) (_ bool, err error) {
	defer m.Deleted(ctx, &err, sub, rg, "Microsoft.DocumentDB/mongoClusters/firewallRules", cluster, name)

	m.mu.Lock()
	defer m.mu.Unlock()

	k := firewallKey(sub, rg, cluster, name)
	_, ok := m.firewall[k]
	delete(m.firewall, k)

	return ok, nil
}

// dropClusterRules removes every rule of the cluster stored under key. The
// caller holds m.mu.
func (m *Mock) dropClusterRules(key string) {
	prefix := key + "/firewallrules/"

	for k := range m.firewall {
		if strings.HasPrefix(k, prefix) {
			delete(m.firewall, k)
		}
	}
}
