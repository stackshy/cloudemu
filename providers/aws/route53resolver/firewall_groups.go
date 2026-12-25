package route53resolver

import (
	"context"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/route53resolver/driver"
)

const (
	failOpenEnabled  = "ENABLED"
	failOpenDisabled = "DISABLED"
	failOpenLocal    = "USE_LOCAL_RESOURCE_SETTING"

	mutationProtectionDisabled = "DISABLED"
	mutationProtectionEnabled  = "ENABLED"
)

func fwRuleGroupNotFound(id string) error {
	return errors.Newf(errors.NotFound, "firewall rule group %q not found", id)
}

// ---- rule groups ----

func (m *Mock) CreateFirewallRuleGroup(
	_ context.Context, creatorRequestID, name string, tags []driver.Tag,
) (*driver.FirewallRuleGroup, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if prior, ok := m.idempotentID("fwrulegroup", creatorRequestID); ok {
		if g, found := m.fwRuleGroups.Get(prior); found {
			out := *g.Clone()

			return &out, nil
		}
	}

	id := idgen.GenerateID("rslvr-frg-")
	g := &driver.FirewallRuleGroup{
		ID:               id,
		ARN:              m.arn("firewall-rule-group/" + id),
		Name:             name,
		CreatorRequestID: creatorRequestID,
		OwnerID:          m.opts.AccountID,
		ShareStatus:      shareStatusNotShared,
		Status:           fwStatusComplete,
		CreatedAt:        m.now(),
		ModifiedAt:       m.now(),
	}
	m.fwRuleGroups.Set(id, g)
	m.rememberIdempotent("fwrulegroup", creatorRequestID, id)

	if len(tags) > 0 {
		m.tags.Set(g.ARN, copyTags(tags))
	}

	out := *g.Clone()

	return &out, nil
}

func (m *Mock) GetFirewallRuleGroup(_ context.Context, id string) (*driver.FirewallRuleGroup, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	g, ok := m.fwRuleGroups.Get(id)
	if !ok {
		return nil, fwRuleGroupNotFound(id)
	}

	out := *g.Clone()

	return &out, nil
}

func (m *Mock) DeleteFirewallRuleGroup(_ context.Context, id string) (*driver.FirewallRuleGroup, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	g, ok := m.fwRuleGroups.Get(id)
	if !ok {
		return nil, fwRuleGroupNotFound(id)
	}

	for _, a := range m.fwAssocs.All() {
		if a.FirewallRuleGroupID == id {
			return nil, conflict("firewall rule group %q still has VPC associations", id)
		}
	}

	for key, rule := range m.fwRules.All() {
		if rule.FirewallRuleGroupID == id {
			m.fwRules.Delete(key)
		}
	}

	m.fwRuleGroups.Delete(id)
	m.fwPolicies.Delete(g.ARN)
	m.tags.Delete(g.ARN)

	out := *g.Clone()
	out.Status = fwStatusDeleting

	return &out, nil
}

func (m *Mock) ListFirewallRuleGroups(_ context.Context, o driver.ListOptions) ([]driver.FirewallRuleGroup, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	return paginate(sortedValues(m.fwRuleGroups.All(), cloneFWRuleGroup), o, boundsDefault)
}

func (m *Mock) PutFirewallRuleGroupPolicy(_ context.Context, arn, policy string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.fwPolicies.Set(arn, policy)

	return nil
}

func (m *Mock) GetFirewallRuleGroupPolicy(_ context.Context, arn string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	policy, _ := m.fwPolicies.Get(arn)

	return policy, nil
}

// ---- associations ----

func (m *Mock) AssociateFirewallRuleGroup(
	_ context.Context, in *driver.AssociateFirewallRuleGroupInput,
) (*driver.FirewallRuleGroupAssociation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.fwRuleGroups.Has(in.FirewallRuleGroupID) {
		return nil, fwRuleGroupNotFound(in.FirewallRuleGroupID)
	}

	for _, a := range m.fwAssocs.All() {
		if a.FirewallRuleGroupID == in.FirewallRuleGroupID && a.VPCID == in.VPCID {
			return nil, errors.Newf(errors.AlreadyExists,
				"firewall rule group %q is already associated with vpc %q", in.FirewallRuleGroupID, in.VPCID)
		}
	}

	id := idgen.GenerateID("rslvr-frgassoc-")

	mp := in.MutationProtection
	if mp == "" {
		mp = mutationProtectionDisabled
	}

	a := &driver.FirewallRuleGroupAssociation{
		ID:                  id,
		ARN:                 m.arn("firewall-rule-group-association/" + id),
		Name:                in.Name,
		CreatorRequestID:    in.CreatorRequestID,
		FirewallRuleGroupID: in.FirewallRuleGroupID,
		VPCID:               in.VPCID,
		Priority:            in.Priority,
		MutationProtection:  mp,
		Status:              fwStatusComplete,
		CreatedAt:           m.now(),
		ModifiedAt:          m.now(),
	}
	m.fwAssocs.Set(id, a)

	if len(in.Tags) > 0 {
		m.tags.Set(a.ARN, copyTags(in.Tags))
	}

	out := *a.Clone()

	return &out, nil
}

func (m *Mock) DisassociateFirewallRuleGroup(
	_ context.Context, assocID string,
) (*driver.FirewallRuleGroupAssociation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	a, ok := m.fwAssocs.Get(assocID)
	if !ok {
		return nil, fwAssocNotFound(assocID)
	}

	if a.MutationProtection == mutationProtectionEnabled {
		return nil, mutationProtected(assocID)
	}

	m.fwAssocs.Delete(assocID)
	m.tags.Delete(a.ARN)

	out := *a.Clone()
	out.Status = fwStatusDeleting

	return &out, nil
}

func (m *Mock) GetFirewallRuleGroupAssociation(
	_ context.Context, assocID string,
) (*driver.FirewallRuleGroupAssociation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	a, ok := m.fwAssocs.Get(assocID)
	if !ok {
		return nil, fwAssocNotFound(assocID)
	}

	out := *a.Clone()

	return &out, nil
}

func (m *Mock) ListFirewallRuleGroupAssociations(
	_ context.Context, o driver.ListOptions,
) ([]driver.FirewallRuleGroupAssociation, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	return paginate(sortedValues(m.fwAssocs.All(), cloneFWAssoc), o, boundsDefault)
}

func (m *Mock) UpdateFirewallRuleGroupAssociation(
	_ context.Context, in *driver.UpdateFirewallRuleGroupAssociationInput,
) (*driver.FirewallRuleGroupAssociation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var out driver.FirewallRuleGroupAssociation

	found, err := m.fwAssocs.Mutate(in.ID, func(p **driver.FirewallRuleGroupAssociation) error {
		a := *p
		if err := checkAssocMutable(a, in); err != nil {
			return err
		}

		if in.Name != nil {
			a.Name = *in.Name
		}

		if in.Priority != nil {
			a.Priority = *in.Priority
		}

		if in.MutationProtection != nil {
			a.MutationProtection = *in.MutationProtection
		}

		a.ModifiedAt = m.now()
		out = *a.Clone()

		return nil
	})
	if !found {
		return nil, fwAssocNotFound(in.ID)
	}

	if err != nil {
		return nil, err
	}

	out.Status = fwStatusUpdating

	return &out, nil
}

func fwAssocNotFound(id string) error {
	return errors.Newf(errors.NotFound, "firewall rule group association %q not found", id)
}

// ---- firewall configs ----

// firewallConfigFor materializes a default per-VPC config (fail-open disabled).
// Caller holds m.mu.
func (m *Mock) firewallConfigFor(resourceID string) *driver.FirewallConfig {
	if c, ok := m.fwConfigs.Get(resourceID); ok {
		return c
	}

	c := &driver.FirewallConfig{
		ID:               idgen.GenerateID("rslvr-fc-"),
		OwnerID:          m.opts.AccountID,
		ResourceID:       resourceID,
		FirewallFailOpen: failOpenDisabled,
	}
	m.fwConfigs.Set(resourceID, c)

	return c
}

func (m *Mock) GetFirewallConfig(_ context.Context, resourceID string) (*driver.FirewallConfig, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if c, ok := m.fwConfigs.Get(resourceID); ok {
		out := *c.Clone()

		return &out, nil
	}

	// A pure read never persists: return the AWS default (fail-open disabled).
	return &driver.FirewallConfig{
		OwnerID:          m.opts.AccountID,
		ResourceID:       resourceID,
		FirewallFailOpen: failOpenDisabled,
	}, nil
}

func (m *Mock) UpdateFirewallConfig(
	_ context.Context, resourceID, failOpen string,
) (*driver.FirewallConfig, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.firewallConfigFor(resourceID)

	var out driver.FirewallConfig

	_, _ = m.fwConfigs.Mutate(resourceID, func(p **driver.FirewallConfig) error {
		(*p).FirewallFailOpen = failOpenValue(failOpen)
		out = *(*p).Clone()

		return nil
	})

	return &out, nil
}

// failOpenValue normalizes the request fail-open value to a stored status.
func failOpenValue(v string) string {
	switch v {
	case failOpenEnabled:
		return failOpenEnabled
	case failOpenLocal:
		return failOpenLocal
	default:
		return failOpenDisabled
	}
}

func (m *Mock) ListFirewallConfigs(_ context.Context, o driver.ListOptions) ([]driver.FirewallConfig, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	return paginate(sortedValues(m.fwConfigs.All(), cloneFWConfig), o, boundsFirewallConfig)
}

func (*Mock) ListFirewallRuleTypes(_ context.Context, o driver.ListOptions) ([]driver.FirewallRuleType, string, error) {
	kept, err := applyFilters(firewallRuleTypeCatalog(), o.Filters, ruleTypeFilters)
	if err != nil {
		return nil, "", err
	}

	for _, f := range o.Filters {
		for _, v := range f.Values {
			if !validRuleTypeVariant(v) {
				return nil, "", errors.Newf(errors.InvalidArgument, "RuleType %q is not a supported rule type", v)
			}
		}
	}

	return paginate(kept, o, boundsDefault)
}

func cloneFWAssoc(x *driver.FirewallRuleGroupAssociation) driver.FirewallRuleGroupAssociation {
	return *x.Clone()
}

func cloneFWConfig(x *driver.FirewallConfig) driver.FirewallConfig { return *x.Clone() }

func cloneFWRuleGroup(x *driver.FirewallRuleGroup) driver.FirewallRuleGroup { return *x.Clone() }
