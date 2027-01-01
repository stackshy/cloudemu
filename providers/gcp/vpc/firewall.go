package vpc

import (
	"cmp"
	"context"
	"net"
	"path"
	"slices"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

var _ driver.GCPFirewalls = (*Mock)(nil)

// The documented default and range of a firewall rule's priority, and the
// source of an ingress rule that names none.
const (
	defaultFirewallPriority = 1000
	maxFirewallPriority     = 65535
	anySource               = "0.0.0.0/0"
)

func firewallKey(project, name string) string { return project + "/" + name }

func firewallNotFound(name string) error {
	return cerrors.Newf(cerrors.NotFound, "firewall %s not found", name)
}

// InsertGCPFirewall creates a firewall rule. Without a network it belongs to the
// project's default network.
//
//cloudemu:operation compute
func (m *Mock) InsertGCPFirewall(ctx context.Context, cfg *driver.GCPFirewallConfig) (*driver.GCPFirewall, error) {
	if err := checkNewName(cfg.Name); err != nil {
		return nil, err
	}

	project := m.project(ctx)

	m.firewallMu.Lock()
	defer m.firewallMu.Unlock()

	if m.firewalls.Has(firewallKey(project, cfg.Name)) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "firewall %s already exists", cfg.Name)
	}

	f, err := m.buildFirewall(newFirewall(&driver.GCPFirewall{
		ID: idgen.GCPID(project, collFirewalls, idgen.GenerateID("fw-")), Project: project, Name: cfg.Name, CreatedAt: m.opts.Clock.Now(),
	}), cfg)
	if err != nil {
		return nil, err
	}

	m.firewalls.Set(firewallKey(project, cfg.Name), f)

	return f.Clone(), nil
}

// GetGCPFirewall returns a firewall rule of the request's project.
func (m *Mock) GetGCPFirewall(ctx context.Context, name string) (*driver.GCPFirewall, error) {
	f, ok := m.firewalls.Get(firewallKey(m.project(ctx), name))
	if !ok {
		return nil, firewallNotFound(name)
	}

	return f.Clone(), nil
}

// ListGCPFirewalls returns the project's firewall rules by name, or every
// project's for scope.AllProjects.
func (m *Mock) ListGCPFirewalls(ctx context.Context) ([]driver.GCPFirewall, error) {
	every, project := scope.IsAllProjects(ctx), m.project(ctx)

	out := []driver.GCPFirewall{}

	for _, f := range m.firewalls.SortedValues() {
		if every || f.Project == project {
			out = append(out, *f.Clone())
		}
	}

	return out, nil
}

// PatchGCPFirewall changes the fields cfg carries.
//
//cloudemu:operation compute
func (m *Mock) PatchGCPFirewall(ctx context.Context, name string, cfg *driver.GCPFirewallConfig) (*driver.GCPFirewall, error) {
	return m.writeFirewall(ctx, name, cfg, (*driver.GCPFirewall).Clone)
}

// UpdateGCPFirewall replaces the rule: a field cfg leaves out goes back to its
// default. The network stays when cfg has none.
//
//cloudemu:operation compute
func (m *Mock) UpdateGCPFirewall(ctx context.Context, name string, cfg *driver.GCPFirewallConfig) (*driver.GCPFirewall, error) {
	return m.writeFirewall(ctx, name, cfg, newFirewall)
}

// writeFirewall stores the rule that cfg makes of base, taken from the stored
// one.
func (m *Mock) writeFirewall(
	ctx context.Context, name string, cfg *driver.GCPFirewallConfig, base func(*driver.GCPFirewall) *driver.GCPFirewall,
) (*driver.GCPFirewall, error) {
	key := firewallKey(m.project(ctx), name)

	m.firewallMu.Lock()
	defer m.firewallMu.Unlock()

	cur, ok := m.firewalls.Get(key)
	if !ok {
		return nil, firewallNotFound(name)
	}

	if err := m.checkImmutableFields(cur, cfg); err != nil {
		return nil, err
	}

	f, err := m.buildFirewall(base(cur), cfg)
	if err != nil {
		return nil, err
	}

	// https://cloud.google.com/firewall/docs/using-firewalls#updating_firewall_rules
	if (len(cur.Denied) == 0) != (len(f.Denied) == 0) {
		return nil, invalidField("resource.allowed", "", "The action of a firewall rule cannot be changed.")
	}

	m.firewalls.Set(key, f)

	return f.Clone(), nil
}

// checkImmutableFields refuses a change of the network or direction of the rule
// cur. A network that does not exist is NotFound. The caller holds firewallMu.
func (m *Mock) checkImmutableFields(cur *driver.GCPFirewall, cfg *driver.GCPFirewallConfig) error {
	if p, _ := peerOf(cfg.Network, cur.Project); cfg.Network != "" && p != cur.Project {
		return invalidField("resource.network", cfg.Network, "The network of a firewall rule cannot be changed.")
	}

	if cfg.Network != "" {
		v, err := m.interfaceNetwork(cur.Project, cfg.Network)
		if err != nil {
			return err
		}

		if v.ID != cur.NetworkID {
			return invalidField("resource.network", cfg.Network, "The network of a firewall rule cannot be changed.")
		}
	}

	if cfg.Direction != "" && cfg.Direction != cur.Direction {
		if cfg.Direction != driver.GCPFirewallIngress && cfg.Direction != driver.GCPFirewallEgress {
			return invalidField("resource.direction", cfg.Direction, "Must be INGRESS or EGRESS.")
		}

		return invalidField("resource.direction", cfg.Direction, "The direction of a firewall rule cannot be changed.")
	}

	return nil
}

// DeleteGCPFirewall removes a firewall rule.
//
//cloudemu:operation compute
func (m *Mock) DeleteGCPFirewall(ctx context.Context, name string) error {
	m.firewallMu.Lock()
	defer m.firewallMu.Unlock()

	if !m.firewalls.Delete(firewallKey(m.project(ctx), name)) {
		return firewallNotFound(name)
	}

	return nil
}

// newFirewall is a rule with the identity, network and direction of f and every
// other field at its default.
func newFirewall(f *driver.GCPFirewall) *driver.GCPFirewall {
	return &driver.GCPFirewall{
		ID: f.ID, Project: f.Project, Name: f.Name, CreatedAt: f.CreatedAt, NetworkID: f.NetworkID, Network: f.Network,
		Direction: cmp.Or(f.Direction, driver.GCPFirewallIngress), Priority: defaultFirewallPriority,
	}
}

// buildFirewall lays cfg over f and checks the result. The caller holds
// firewallMu, so the network it finds cannot be deleted before the write.
func (m *Mock) buildFirewall(f *driver.GCPFirewall, cfg *driver.GCPFirewallConfig) (*driver.GCPFirewall, error) {
	mergeFirewall(f, cfg)

	// Filled in before the check: the default is an IPv4 range like any other.
	if f.Direction == driver.GCPFirewallIngress && len(f.SourceRanges)+len(f.SourceTags)+len(f.SourceServiceAccounts) == 0 {
		f.SourceRanges = []string{anySource}
	}

	if err := checkFirewall(f); err != nil {
		return nil, err
	}

	if cfg.Network != "" || f.NetworkID == "" {
		v, err := m.interfaceNetwork(f.Project, cfg.Network)
		if err != nil {
			return nil, err
		}

		f.NetworkID, f.Network = v.ID, v.Tags[NetworkNameTag]
		if f.Network == "" {
			f.Network = path.Base(v.ID)
		}
	}

	return f, nil
}

func mergeFirewall(f *driver.GCPFirewall, cfg *driver.GCPFirewallConfig) {
	clearFirewallFields(f, cfg.ClearFields)

	if cfg.Direction != "" {
		f.Direction = cfg.Direction
	}

	setValue(&f.Description, cfg.Description)
	setValue(&f.Priority, cfg.Priority)

	if cfg.Disabled != nil {
		disabled := *cfg.Disabled
		f.Disabled = &disabled
	}

	if cfg.LogConfig != nil {
		logs := *cfg.LogConfig
		f.LogConfig = &logs
	}

	setRules(&f.Allowed, cfg.Allowed)
	setRules(&f.Denied, cfg.Denied)
	setList(&f.SourceRanges, cfg.SourceRanges)
	setList(&f.DestinationRanges, cfg.DestinationRanges)
	setList(&f.SourceTags, cfg.SourceTags)
	setList(&f.TargetTags, cfg.TargetTags)
	setList(&f.SourceServiceAccounts, cfg.SourceServiceAccounts)
	setList(&f.TargetServiceAccounts, cfg.TargetServiceAccounts)
}

// clearFirewallFields resets the named mutable fields to their unset values.
// The network and direction are immutable, so a null for them changes nothing.
func clearFirewallFields(f *driver.GCPFirewall, fields []string) {
	resets := map[string]func(){
		"description":           func() { f.Description = "" },
		"priority":              func() { f.Priority = defaultFirewallPriority },
		"allowed":               func() { f.Allowed = nil },
		"denied":                func() { f.Denied = nil },
		"sourceRanges":          func() { f.SourceRanges = nil },
		"destinationRanges":     func() { f.DestinationRanges = nil },
		"sourceTags":            func() { f.SourceTags = nil },
		"targetTags":            func() { f.TargetTags = nil },
		"sourceServiceAccounts": func() { f.SourceServiceAccounts = nil },
		"targetServiceAccounts": func() { f.TargetServiceAccounts = nil },
		"logConfig":             func() { f.LogConfig = nil },
		"disabled":              func() { f.Disabled = nil },
	}

	for _, name := range fields {
		if reset, ok := resets[name]; ok {
			reset()
		}
	}
}

func setValue[T any](dst, src *T) {
	if src != nil {
		*dst = *src
	}
}

func setList(dst *[]string, src []string) {
	if src != nil {
		*dst = slices.Clone(src)
	}
}

func setRules(dst *[]driver.GCPFirewallRule, src []driver.GCPFirewallRule) {
	if src == nil {
		return
	}

	*dst = slices.Clone(src)
	for i := range *dst {
		(*dst)[i].Ports = slices.Clone(src[i].Ports)
	}
}

// checkFirewall checks a complete rule.
func checkFirewall(f *driver.GCPFirewall) error {
	if (len(f.Allowed) == 0) == (len(f.Denied) == 0) {
		return invalidField("resource.allowed", "", "Exactly one of allowed or denied must be specified.")
	}

	if f.Direction != driver.GCPFirewallIngress && f.Direction != driver.GCPFirewallEgress {
		return invalidField("resource.direction", f.Direction, "Must be INGRESS or EGRESS.")
	}

	if f.Priority < 0 || f.Priority > maxFirewallPriority {
		return invalidField("resource.priority", strconv.Itoa(f.Priority),
			"Must be between 0 and "+strconv.Itoa(maxFirewallPriority)+".")
	}

	if err := checkFirewallMatch(f); err != nil {
		return err
	}

	if err := checkFirewallPorts("resource.allowed", f.Allowed); err != nil {
		return err
	}

	if err := checkFirewallPorts("resource.denied", f.Denied); err != nil {
		return err
	}

	if err := checkFirewallProtocols("resource.allowed", f.Allowed); err != nil {
		return err
	}

	return checkFirewallProtocols("resource.denied", f.Denied)
}

// checkFirewallMatch checks the ranges, tags and service accounts a rule
// matches on.
func checkFirewallMatch(f *driver.GCPFirewall) error {
	if err := checkFirewallRanges("resource.sourceRanges", f.SourceRanges); err != nil {
		return err
	}

	if err := checkFirewallRanges("resource.destinationRanges", f.DestinationRanges); err != nil {
		return err
	}

	if err := checkFirewallFamilies(f); err != nil {
		return err
	}

	return checkFirewallTargets(f)
}

// checkFirewallFamilies refuses a rule with both IPv4 and IPv6 ranges
// (https://cloud.google.com/firewall/docs/firewalls).
func checkFirewallFamilies(f *driver.GCPFirewall) error {
	var v4, v6 bool

	for _, s := range slices.Concat(f.SourceRanges, f.DestinationRanges) {
		if strings.Contains(s, ":") {
			v6 = true
		} else {
			v4 = true
		}
	}

	if v4 && v6 {
		return invalidField("resource.sourceRanges", strings.Join(f.SourceRanges, ","),
			"A firewall rule can contain either IPv4 or IPv6 ranges, but not both.")
	}

	return nil
}

// checkFirewallTargets refuses a rule that names both network tags and service
// accounts (https://cloud.google.com/firewall/docs/firewalls).
func checkFirewallTargets(f *driver.GCPFirewall) error {
	if len(f.SourceTags)+len(f.TargetTags) > 0 && len(f.SourceServiceAccounts)+len(f.TargetServiceAccounts) > 0 {
		return invalidField("resource.sourceServiceAccounts", "",
			"Network tags and service accounts cannot be used in the same firewall rule.")
	}

	return nil
}

// checkFirewallPorts requires every port of an allowed or denied list to be a
// port number or a range of them.
func checkFirewallPorts(field string, rules []driver.GCPFirewallRule) error {
	for i := range rules {
		for j, port := range rules[i].Ports {
			if !validPortRange(port) {
				return invalidField(field+"["+strconv.Itoa(i)+"].ports["+strconv.Itoa(j)+"]", port,
					"Must be a port number between 0 and 65535 or a range of them.")
			}
		}
	}

	return nil
}

// checkFirewallRanges checks every entry of a firewall range list.
func checkFirewallRanges(field string, ranges []string) error {
	for i, s := range ranges {
		if err := checkFirewallRange(field+"["+strconv.Itoa(i)+"]", s); err != nil {
			return err
		}
	}

	return nil
}

// checkFirewallRange accepts an IP address, or a CIDR range that starts at its
// network address.
func checkFirewallRange(field, s string) error {
	if net.ParseIP(s) != nil {
		return nil
	}

	ip, n, err := net.ParseCIDR(s)

	switch {
	case err != nil:
		return invalidField(field, s, "Must be a CIDR range.")
	case ip.Equal(n.IP):
		return nil
	case ip.To4() != nil:
		return invalidField(field, s, "Must be a valid IPV4 CIDR address range.")
	}

	return invalidField(field, s, "Must be a valid IPV6 CIDR address range.")
}

const maxIPProtocolNumber = 255

// firewallProtocols are the protocol names a rule may use; any other protocol is
// written as its IANA number.
// https://cloud.google.com/firewall/docs/firewalls#protocols_and_ports
func firewallProtocols() []string {
	return strings.Fields("tcp udp icmp esp ah sctp ipip " + protocolAll)
}

// checkFirewallProtocols checks the protocol of every entry of an allowed or
// denied list.
func checkFirewallProtocols(field string, rules []driver.GCPFirewallRule) error {
	for i := range rules {
		p := rules[i].Protocol
		if slices.Contains(firewallProtocols(), strings.ToLower(p)) {
			continue
		}

		if n, err := strconv.Atoi(p); err == nil && n >= 0 && n <= maxIPProtocolNumber {
			continue
		}

		return invalidField(field+"["+strconv.Itoa(i)+"].IPProtocol", p, "Invalid value for IPProtocol.")
	}

	return nil
}
