package networkfirewall

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	nfdriver "github.com/stackshy/cloudemu/v2/services/networkfirewall/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// networkfirewallSnapshot is the full serialized state of the AWS Network
// Firewall mock. Every memstore store holds a fully-exported *nfdriver pointer
// type, so each round-trips through the generic memstore helper under its exact
// key: firewalls/policies/TLS configs by name, rule groups by the "TYPE/name"
// composite key (so DescribeRuleGroup's type-qualified lookup keeps working
// after a restore), VPC endpoint associations by ARN, flow operations and
// analysis reports by id. The mu-guarded logging and resource-policy maps are
// captured beside the stores. The wired opts is intentionally not serialized.
type networkfirewallSnapshot struct {
	Firewalls       json.RawMessage `json:"firewalls,omitempty"`
	Policies        json.RawMessage `json:"policies,omitempty"`
	RuleGroups      json.RawMessage `json:"ruleGroups,omitempty"`
	TLSConfigs      json.RawMessage `json:"tlsConfigs,omitempty"`
	Associations    json.RawMessage `json:"associations,omitempty"`
	FlowOperations  json.RawMessage `json:"flowOperations,omitempty"`
	AnalysisReports json.RawMessage `json:"analysisReports,omitempty"`
	// Logging maps a firewall name to its logging configuration.
	Logging          map[string]*nfdriver.LoggingConfiguration `json:"logging,omitempty"`
	ResourcePolicies map[string]string                         `json:"resourcePolicies,omitempty"`
}

// Snapshot captures the mock's entire state as JSON. IncludeBodies is unused. Network Firewall is
// control-plane only and holds no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var snap networkfirewallSnapshot
	if err := m.snapshotStores(&snap); err != nil {
		return nil, err
	}

	if len(m.logging) > 0 {
		snap.Logging = make(map[string]*nfdriver.LoggingConfiguration, len(m.logging))
		for name, cfg := range m.logging {
			snap.Logging[name] = cfg
		}
	}

	if len(m.resourcePolicies) > 0 {
		snap.ResourcePolicies = make(map[string]string, len(m.resourcePolicies))
		for arn, p := range m.resourcePolicies {
			snap.ResourcePolicies[arn] = p
		}
	}

	return snapshot.Encoded(snap)
}

func (m *Mock) snapshotStores(snap *networkfirewallSnapshot) error {
	dumps := []struct {
		dst *json.RawMessage
		fn  func() ([]byte, error)
	}{
		{&snap.Firewalls, m.firewalls.Snapshot},
		{&snap.Policies, m.policies.Snapshot},
		{&snap.RuleGroups, m.ruleGroups.Snapshot},
		{&snap.TLSConfigs, m.tlsConfigs.Snapshot},
		{&snap.Associations, m.associations.Snapshot},
		{&snap.FlowOperations, m.flowOperations.Snapshot},
		{&snap.AnalysisReports, m.analysisReports.Snapshot},
	}

	for _, d := range dumps {
		b, err := d.fn()
		if err != nil {
			return fmt.Errorf("networkfirewall: snapshot store: %w", err)
		}

		*d.dst = b
	}

	return nil
}

// Restore rebuilds the mock's state under the original identities: every
// resource name and ARN (and the ARN cross-references records hold) is
// preserved, so a restore is transparent to clients.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap networkfirewallSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("networkfirewall: parse snapshot: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.restoreStores(&snap); err != nil {
		return err
	}

	if snap.Logging != nil {
		m.logging = snap.Logging
	}

	if snap.ResourcePolicies != nil {
		m.resourcePolicies = snap.ResourcePolicies
	}

	return nil
}

func (m *Mock) restoreStores(snap *networkfirewallSnapshot) error {
	loads := []struct {
		src json.RawMessage
		fn  func([]byte) error
	}{
		{snap.Firewalls, m.firewalls.LoadSnapshot},
		{snap.Policies, m.policies.LoadSnapshot},
		{snap.RuleGroups, m.ruleGroups.LoadSnapshot},
		{snap.TLSConfigs, m.tlsConfigs.LoadSnapshot},
		{snap.Associations, m.associations.LoadSnapshot},
		{snap.FlowOperations, m.flowOperations.LoadSnapshot},
		{snap.AnalysisReports, m.analysisReports.LoadSnapshot},
	}

	for _, l := range loads {
		if len(l.src) == 0 {
			continue
		}

		if err := l.fn(l.src); err != nil {
			return fmt.Errorf("networkfirewall: restore store: %w", err)
		}
	}

	return nil
}
