package clouddns

import (
	"context"
	"maps"
	"sort"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/dns/driver"
)

// behaviorBypass is the only non-default response policy rule behavior.
const behaviorBypass = "bypassResponsePolicy"

func cloneResponsePolicy(in *driver.GCPResponsePolicy) *driver.GCPResponsePolicy {
	out := *in
	out.Networks = append([]string(nil), in.Networks...)
	out.GKEClusters = append([]string(nil), in.GKEClusters...)

	if in.Labels != nil {
		out.Labels = maps.Clone(in.Labels)
	}

	return &out
}

func responsePolicyNotFound(name string) error {
	return cerrors.Newf(cerrors.NotFound, "The 'parameters.responsePolicy' resource named '%s' does not exist.", name)
}

func validateResponsePolicy(p *driver.GCPResponsePolicy) error {
	if !validResourceName(p.Name) {
		return cerrors.Newf(cerrors.InvalidArgument, "Invalid value for 'entity.responsePolicy.responsePolicyName': '%s'", p.Name)
	}

	return validateNetworks(p.Networks)
}

// CreateResponsePolicy creates a response policy.
func (m *Mock) CreateResponsePolicy(_ context.Context, project string, p *driver.GCPResponsePolicy) (*driver.GCPResponsePolicy, error) {
	if err := validateResponsePolicy(p); err != nil {
		return nil, err
	}

	m.extMu.Lock()
	defer m.extMu.Unlock()

	key := scopedKey(project, p.Name)
	if !m.responsePolicies.Has(key) {
		if err := m.checkResponsePolicyNetworks(key, p.Networks); err != nil {
			return nil, err
		}
	}

	stored := cloneResponsePolicy(p)
	stored.ID = numericID(idgen.GenerateID("rpolicy-"))

	if !m.responsePolicies.SetIfAbsent(key, *stored) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "The resource 'entity.responsePolicy' named '%s' already exists", p.Name)
	}

	return cloneResponsePolicy(stored), nil
}

// checkResponsePolicyNetworks enforces that a VPC network has at most one
// response policy. The caller holds extMu.
func (m *Mock) checkResponsePolicyNetworks(self string, networks []string) error {
	for k, p := range m.responsePolicies.All() {
		if k == self {
			continue
		}

		if n, ok := sharedNetwork(p.Networks, networks); ok {
			return cerrors.Newf(cerrors.InvalidArgument, "Network '%s' is already bound to response policy '%s'.", n, p.Name)
		}
	}

	return nil
}

// GetResponsePolicy returns the named response policy.
func (m *Mock) GetResponsePolicy(_ context.Context, project, name string) (*driver.GCPResponsePolicy, error) {
	p, ok := m.responsePolicies.Get(scopedKey(project, name))
	if !ok {
		return nil, responsePolicyNotFound(name)
	}

	return cloneResponsePolicy(&p), nil
}

// ListResponsePolicies returns the project's response policies ordered by name.
func (m *Mock) ListResponsePolicies(_ context.Context, project string) ([]driver.GCPResponsePolicy, error) {
	out := listScoped(m.responsePolicies, projectPrefix(project), cloneResponsePolicy)
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out, nil
}

// UpdateResponsePolicy replaces the stored response policy, keeping its id.
//
//nolint:dupl // policies and response policies are parallel resource kinds with the same shape
func (m *Mock) UpdateResponsePolicy(_ context.Context, project string, p *driver.GCPResponsePolicy) (*driver.GCPResponsePolicy, error) {
	if err := validateResponsePolicy(p); err != nil {
		return nil, err
	}

	key := scopedKey(project, p.Name)

	m.extMu.Lock()
	defer m.extMu.Unlock()

	cur, ok := m.responsePolicies.Get(key)
	if !ok {
		return nil, responsePolicyNotFound(p.Name)
	}

	if err := m.checkResponsePolicyNetworks(key, p.Networks); err != nil {
		return nil, err
	}

	stored := cloneResponsePolicy(p)
	stored.ID = cur.ID
	m.responsePolicies.Set(key, *stored)

	return cloneResponsePolicy(stored), nil
}

// DeleteResponsePolicy deletes a response policy that has no rules and is not
// attached to a network or GKE cluster.
func (m *Mock) DeleteResponsePolicy(_ context.Context, project, name string) error {
	key := scopedKey(project, name)

	m.extMu.Lock()
	defer m.extMu.Unlock()

	p, ok := m.responsePolicies.Get(key)
	if !ok {
		return responsePolicyNotFound(name)
	}

	if len(p.Networks) > 0 || len(p.GKEClusters) > 0 {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Response policy '%s' is still referenced by a network or GKE cluster and cannot be deleted.", name)
	}

	if m.ruleCount(project, name) > 0 {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Response policy '%s' still has rules and cannot be deleted.", name)
	}

	m.responsePolicies.Delete(key)

	return nil
}

func (m *Mock) ruleCount(project, policy string) int {
	prefix := scopedKey(project, policy) + "/"
	n := 0

	for k := range m.rules.All() {
		if strings.HasPrefix(k, prefix) {
			n++
		}
	}

	return n
}

func cloneRule(in *driver.GCPResponsePolicyRule) *driver.GCPResponsePolicyRule {
	out := *in
	out.LocalData = make([]driver.RuleRecordSet, len(in.LocalData))

	for i := range in.LocalData {
		out.LocalData[i] = in.LocalData[i]
		out.LocalData[i].Rrdatas = append([]string(nil), in.LocalData[i].Rrdatas...)
	}

	if len(in.LocalData) == 0 {
		out.LocalData = nil
	}

	return &out
}

func ruleNotFound(name string) error {
	return cerrors.Newf(cerrors.NotFound, "The 'parameters.responsePolicyRule' resource named '%s' does not exist.", name)
}

func validateRule(r *driver.GCPResponsePolicyRule) error {
	if r.RuleName == "" {
		return cerrors.New(cerrors.InvalidArgument, "Invalid value for 'entity.responsePolicyRule.ruleName': ''")
	}

	if r.DNSName == "" || !strings.HasSuffix(r.DNSName, ".") {
		return cerrors.Newf(cerrors.InvalidArgument, "Invalid value for 'entity.responsePolicyRule.dnsName': '%s'", r.DNSName)
	}

	hasLocal, hasBehavior := len(r.LocalData) > 0, r.Behavior != ""
	if hasLocal == hasBehavior {
		return cerrors.New(cerrors.InvalidArgument,
			"Exactly one of 'localData' or 'behavior' must be set on a response policy rule.")
	}

	if hasBehavior && r.Behavior != behaviorBypass {
		return cerrors.Newf(cerrors.InvalidArgument, "Invalid value for 'entity.responsePolicyRule.behavior': '%s'", r.Behavior)
	}

	return validateLocalData(r)
}

func validateLocalData(r *driver.GCPResponsePolicyRule) error {
	for i := range r.LocalData {
		rs := &r.LocalData[i]
		if rs.Type == "SOA" || rs.Type == "NS" {
			return cerrors.Newf(cerrors.InvalidArgument,
				"Invalid value for 'entity.responsePolicyRule.localData.localDatas[%d].type': '%s'", i, rs.Type)
		}

		if rs.Name != r.DNSName {
			return cerrors.Newf(cerrors.InvalidArgument,
				"Invalid value for 'entity.responsePolicyRule.localData.localDatas[%d].name': '%s'; it must match dnsName '%s'",
				i, rs.Name, r.DNSName)
		}

		if len(rs.Rrdatas) == 0 {
			return cerrors.Newf(cerrors.InvalidArgument, "localDatas[%d] must have at least one rrdata", i)
		}

		if err := driver.ValidateAddresses(rs.Type, rs.Rrdatas); err != nil {
			return cerrors.New(cerrors.InvalidArgument, err.Error())
		}
	}

	return nil
}

func (m *Mock) requireResponsePolicy(project, policy string) error {
	if !m.responsePolicies.Has(scopedKey(project, policy)) {
		return responsePolicyNotFound(policy)
	}

	return nil
}

// CreateResponsePolicyRule adds a rule to a response policy.
func (m *Mock) CreateResponsePolicyRule(
	_ context.Context, project, policy string, r *driver.GCPResponsePolicyRule,
) (*driver.GCPResponsePolicyRule, error) {
	m.extMu.Lock()
	defer m.extMu.Unlock()

	if err := m.requireResponsePolicy(project, policy); err != nil {
		return nil, err
	}

	if err := validateRule(r); err != nil {
		return nil, err
	}

	if !m.rules.SetIfAbsent(scopedKey(project, policy, r.RuleName), *cloneRule(r)) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "The resource 'entity.responsePolicyRule' named '%s' already exists", r.RuleName)
	}

	return cloneRule(r), nil
}

// GetResponsePolicyRule returns one rule of a response policy.
func (m *Mock) GetResponsePolicyRule(_ context.Context, project, policy, rule string) (*driver.GCPResponsePolicyRule, error) {
	if err := m.requireResponsePolicy(project, policy); err != nil {
		return nil, err
	}

	r, ok := m.rules.Get(scopedKey(project, policy, rule))
	if !ok {
		return nil, ruleNotFound(rule)
	}

	return cloneRule(&r), nil
}

// ListResponsePolicyRules returns the policy's rules ordered by rule name.
func (m *Mock) ListResponsePolicyRules(_ context.Context, project, policy string) ([]driver.GCPResponsePolicyRule, error) {
	if err := m.requireResponsePolicy(project, policy); err != nil {
		return nil, err
	}

	prefix := scopedKey(project, policy) + "/"
	out := []driver.GCPResponsePolicyRule{}

	for k, r := range m.rules.All() {
		if strings.HasPrefix(k, prefix) {
			out = append(out, *cloneRule(&r))
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].RuleName < out[j].RuleName })

	return out, nil
}

// UpdateResponsePolicyRule replaces the stored rule of the same name.
func (m *Mock) UpdateResponsePolicyRule(
	_ context.Context, project, policy string, r *driver.GCPResponsePolicyRule,
) (*driver.GCPResponsePolicyRule, error) {
	m.extMu.Lock()
	defer m.extMu.Unlock()

	if err := m.requireResponsePolicy(project, policy); err != nil {
		return nil, err
	}

	key := scopedKey(project, policy, r.RuleName)
	if !m.rules.Has(key) {
		return nil, ruleNotFound(r.RuleName)
	}

	if err := validateRule(r); err != nil {
		return nil, err
	}

	m.rules.Set(key, *cloneRule(r))

	return cloneRule(r), nil
}

// DeleteResponsePolicyRule deletes one rule.
func (m *Mock) DeleteResponsePolicyRule(_ context.Context, project, policy, rule string) error {
	if err := m.requireResponsePolicy(project, policy); err != nil {
		return err
	}

	if !m.rules.Delete(scopedKey(project, policy, rule)) {
		return ruleNotFound(rule)
	}

	return nil
}
