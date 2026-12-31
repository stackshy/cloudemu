package vpc

import (
	"context"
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

	f, err := m.buildFirewall(base(cur), cfg)
	if err != nil {
		return nil, err
	}

	m.firewalls.Set(key, f)

	return f.Clone(), nil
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

// newFirewall is a rule with the identity and network of f and every other
// field at its default.
func newFirewall(f *driver.GCPFirewall) *driver.GCPFirewall {
	return &driver.GCPFirewall{
		ID: f.ID, Project: f.Project, Name: f.Name, CreatedAt: f.CreatedAt, NetworkID: f.NetworkID, Network: f.Network,
		Direction: driver.GCPFirewallIngress, Priority: defaultFirewallPriority,
	}
}

// buildFirewall lays cfg over f and checks the result. The caller holds
// firewallMu, so the network it finds cannot be deleted before the write.
func (m *Mock) buildFirewall(f *driver.GCPFirewall, cfg *driver.GCPFirewallConfig) (*driver.GCPFirewall, error) {
	mergeFirewall(f, cfg)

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

	if f.Direction == driver.GCPFirewallIngress && len(f.SourceRanges)+len(f.SourceTags)+len(f.SourceServiceAccounts) == 0 {
		f.SourceRanges = []string{anySource}
	}

	return f, nil
}

func mergeFirewall(f *driver.GCPFirewall, cfg *driver.GCPFirewallConfig) {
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

	if err := checkFirewallProtocols("resource.allowed", f.Allowed); err != nil {
		return err
	}

	return checkFirewallProtocols("resource.denied", f.Denied)
}

const maxIPProtocolNumber = 255

// firewallProtocols are the protocol names a rule may use; any other protocol is
// written as its IANA number.
// https://cloud.google.com/firewall/docs/firewalls#protocols_and_ports
func firewallProtocols() []string {
	return []string{"tcp", "udp", "icmp", "esp", "ah", "sctp", "ipip", "all"}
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
