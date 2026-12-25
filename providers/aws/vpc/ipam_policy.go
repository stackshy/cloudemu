package vpc

import (
	"context"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// CreateIpamPolicy creates an allocation policy for an IPAM.
func (m *Mock) CreateIpamPolicy(_ context.Context, ipamID string, tags map[string]string) (*driver.IpamPolicy, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	ipam, ok := m.ipams.Get(ipamID)
	if !ok {
		return nil, errors.Newf(errors.InvalidArgument, "ipam %q not found", ipamID)
	}

	id := idgen.GenerateID("ipam-policy-")
	p := &driver.IpamPolicy{
		ID: id, ARN: m.ipamARN("ipam-policy/" + id), IpamID: ipamID, IpamRegion: ipam.Region,
		OwnerID: m.opts.AccountID, State: "create-complete", Tags: copyTags(tags),
	}
	m.ipamPolicies.Set(id, p)

	out := *p.Clone()

	return &out, nil
}

// DeleteIpamPolicy deletes an IPAM policy.
func (m *Mock) DeleteIpamPolicy(_ context.Context, id string) (*driver.IpamPolicy, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	p, ok := m.ipamPolicies.Get(id)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "ipam policy %q not found", id)
	}

	m.ipamPolicies.Delete(id)

	out := *p.Clone()
	out.State = ipamStateDeleteComplete

	return &out, nil
}

// DescribeIpamPolicies returns policies matching ids.
func (m *Mock) DescribeIpamPolicies(_ context.Context, ids []string) ([]driver.IpamPolicy, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return describeResources(m.ipamPolicies, ids, cloneIpamPolicy), nil
}

// EnableIpamPolicy enables a policy (optionally for an org target).
func (m *Mock) EnableIpamPolicy(_ context.Context, id, _ string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.setIpamPolicyEnabled(id, true) {
		return "", errors.Newf(errors.NotFound, "ipam policy %q not found", id)
	}

	return id, nil
}

// DisableIpamPolicy disables a policy.
func (m *Mock) DisableIpamPolicy(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.setIpamPolicyEnabled(id, false) {
		return errors.Newf(errors.NotFound, "ipam policy %q not found", id)
	}

	return nil
}

// setIpamPolicyEnabled stores the enabled flag of a policy; false when the
// policy does not exist.
func (m *Mock) setIpamPolicyEnabled(id string, enabled bool) bool {
	found, _ := m.ipamPolicies.Mutate(id, func(p **driver.IpamPolicy) error {
		(*p).Enabled = enabled

		return nil
	})

	return found
}

// GetEnabledIpamPolicy returns the currently-enabled policy, if any.
func (m *Mock) GetEnabledIpamPolicy(_ context.Context) (policyID string, enabled bool, managedBy string, err error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	for _, p := range m.ipamPolicies.SortedValues() {
		if p.Enabled {
			return p.ID, true, m.opts.AccountID, nil
		}
	}

	return "", false, "", nil
}

// ModifyIpamPolicyAllocationRules replaces a policy's allocation rules and the
// locale/resource-type the document is scoped to, returning the updated policy.
func (m *Mock) ModifyIpamPolicyAllocationRules(
	_ context.Context, id, locale, resourceType string, rules []driver.IpamAllocationRule,
) (*driver.IpamPolicy, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var out driver.IpamPolicy

	if found, _ := m.ipamPolicies.Mutate(id, func(pp **driver.IpamPolicy) error {
		p := *pp
		p.Locale = locale
		p.ResourceType = resourceType
		p.AllocationRules = append([]driver.IpamAllocationRule(nil), rules...)
		out = *p.Clone()

		return nil
	}); !found {
		return nil, errors.Newf(errors.NotFound, "ipam policy %q not found", id)
	}

	return &out, nil
}

// GetIpamPolicyAllocationRules returns the policy carrying its allocation-rule
// document (rules + locale + resource type).
func (m *Mock) GetIpamPolicyAllocationRules(_ context.Context, id string) (*driver.IpamPolicy, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	p, ok := m.ipamPolicies.Get(id)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "ipam policy %q not found", id)
	}

	out := *p.Clone()

	return &out, nil
}

// GetIpamPolicyOrganizationTargets returns the org targets a policy applies to.
// The emulator is single-account, so it reports the configured account.
func (m *Mock) GetIpamPolicyOrganizationTargets(_ context.Context, id string) ([]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if !m.ipamPolicies.Has(id) {
		return nil, errors.Newf(errors.NotFound, "ipam policy %q not found", id)
	}

	return []string{m.opts.AccountID}, nil
}

// EnableIpamOrganizationAdminAccount delegates IPAM admin to an account.
func (*Mock) EnableIpamOrganizationAdminAccount(_ context.Context, accountID string) (bool, error) {
	if accountID == "" {
		return false, errors.New(errors.InvalidArgument, "delegatedAdminAccountId is required")
	}

	return true, nil
}

// DisableIpamOrganizationAdminAccount removes the delegated IPAM admin.
func (*Mock) DisableIpamOrganizationAdminAccount(_ context.Context, accountID string) (bool, error) {
	if accountID == "" {
		return false, errors.New(errors.InvalidArgument, "delegatedAdminAccountId is required")
	}

	return true, nil
}

func cloneIpamPolicy(x *driver.IpamPolicy) driver.IpamPolicy { return *x.Clone() }
