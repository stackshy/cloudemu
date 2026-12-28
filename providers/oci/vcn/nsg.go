package vcn

import (
	"context"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/ocierr"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

type nsgData struct {
	ID           string
	Name         string
	Description  string
	VCNID        string
	IngressRules []driver.SecurityRule
	EgressRules  []driver.SecurityRule
	Tags         map[string]string
}

// CreateSecurityGroup creates a network security group in a VCN. An NSG is
// empty on creation; OCI's default-allow rules live on the security list.
func (m *Mock) CreateSecurityGroup(ctx context.Context, cfg driver.SecurityGroupConfig) (*driver.SecurityGroupInfo, error) {
	if err := ocierr.CheckCompartment(ctx); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if cfg.VPCID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "VCN OCID is required")
	}

	if !m.vcns.Has(cfg.VPCID) {
		return nil, cerrors.Newf(cerrors.NotFound, "VCN %q not found", cfg.VPCID)
	}

	id := m.newOCID(typeNSG)
	nsg := &nsgData{
		ID:           id,
		Name:         cfg.Name,
		Description:  cfg.Description,
		VCNID:        cfg.VPCID,
		IngressRules: []driver.SecurityRule{},
		EgressRules:  []driver.SecurityRule{},
		Tags:         copyTags(cfg.Tags),
	}

	m.nsgs.Set(id, nsg)
	m.record(ctx, id)

	info := toNSGInfo(nsg)

	return &info, nil
}

// DeleteSecurityGroup deletes a network security group, refusing while VNICs
// are still members of it.
func (m *Mock) DeleteSecurityGroup(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.nsgs.Has(id) {
		return nsgNotFound(id)
	}

	for _, v := range m.vnics.All() {
		for _, member := range v.NSGIDs {
			if member == id {
				return cerrors.Newf(cerrors.FailedPrecondition,
					"network security group %q still has VNICs in it", id)
			}
		}
	}

	m.nsgs.Delete(id)
	m.forget(id)

	return nil
}

// DescribeSecurityGroups returns NSGs matching the given OCIDs, or all if empty.
func (m *Mock) DescribeSecurityGroups(_ context.Context, ids []string) ([]driver.SecurityGroupInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return describeResources(m.nsgs, ids, toNSGInfo), nil
}

// AddIngressRule adds an ingress security rule to an NSG.
func (m *Mock) AddIngressRule(_ context.Context, groupID string, rule driver.SecurityRule) error {
	defaultSource(&rule)

	if err := driver.ValidateSecurityRule(&rule); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	return mutate(m.nsgs, groupID, nsgNotFound(groupID), func(nsg *nsgData) error {
		next, err := addRule(nsg.IngressRules, rule, "ingress", groupID)
		if err != nil {
			return err
		}

		nsg.IngressRules = next

		return nil
	})
}

// AddEgressRule adds an egress security rule to an NSG.
func (m *Mock) AddEgressRule(_ context.Context, groupID string, rule driver.SecurityRule) error {
	defaultSource(&rule)

	if err := driver.ValidateSecurityRule(&rule); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	return mutate(m.nsgs, groupID, nsgNotFound(groupID), func(nsg *nsgData) error {
		next, err := addRule(nsg.EgressRules, rule, "egress", groupID)
		if err != nil {
			return err
		}

		nsg.EgressRules = next

		return nil
	})
}

// RemoveIngressRule removes a matching ingress rule from an NSG.
func (m *Mock) RemoveIngressRule(_ context.Context, groupID string, rule driver.SecurityRule) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	return mutate(m.nsgs, groupID, nsgNotFound(groupID), func(nsg *nsgData) error {
		remaining, found := dropRule(nsg.IngressRules, rule)
		if !found {
			return cerrors.Newf(cerrors.NotFound, "ingress rule not found in network security group %q", groupID)
		}

		nsg.IngressRules = remaining

		return nil
	})
}

// RemoveEgressRule removes a matching egress rule from an NSG.
func (m *Mock) RemoveEgressRule(_ context.Context, groupID string, rule driver.SecurityRule) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	return mutate(m.nsgs, groupID, nsgNotFound(groupID), func(nsg *nsgData) error {
		remaining, found := dropRule(nsg.EgressRules, rule)
		if !found {
			return cerrors.Newf(cerrors.NotFound, "egress rule not found in network security group %q", groupID)
		}

		nsg.EgressRules = remaining

		return nil
	})
}

// UpdateSecurityGroupTags merges freeform tags into the NSG's tag map.
func (m *Mock) UpdateSecurityGroupTags(_ context.Context, id string, tags map[string]string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.nsgs.Update(id, func(nsg *nsgData) *nsgData {
		nsg.Tags = mergeTagMap(nsg.Tags, tags)
		return nsg
	}) {
		return nsgNotFound(id)
	}

	return nil
}

// RemoveSecurityGroupTags removes the given freeform tag keys from an NSG.
func (m *Mock) RemoveSecurityGroupTags(_ context.Context, id string, keys []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.nsgs.Update(id, func(nsg *nsgData) *nsgData {
		nsg.Tags = removeTagMapKeys(nsg.Tags, keys)
		return nsg
	}) {
		return nsgNotFound(id)
	}

	return nil
}

// defaultSource opens a rule to every address when it names no source or
// destination of any kind.
func defaultSource(rule *driver.SecurityRule) {
	if rule.IPv6CIDR == "" && rule.PrefixListID == "" && rule.ReferencedGroupID == "" {
		rule.CIDR = orAnywhere(rule.CIDR)
	}
}

func nsgNotFound(id string) error {
	return cerrors.Newf(cerrors.NotFound, "network security group %q not found", id)
}

// addRule appends a rule, refusing an exact duplicate. A portable rule carries
// no identity of its own, so the wire layer addresses one by its contents and
// two identical rules would share a handle.
func addRule(
	rules []driver.SecurityRule, rule driver.SecurityRule, direction, groupID string,
) ([]driver.SecurityRule, error) {
	for _, r := range rules {
		defaultSource(&r)

		if r.Equal(&rule) {
			return nil, cerrors.Newf(cerrors.AlreadyExists,
				"%s rule already exists in network security group %q", direction, groupID)
		}
	}

	return append(rules, rule), nil
}

// dropRule removes the rule equal to want, reporting whether it was there. A
// restored rule can lack a source, so a rule that is equal only once both have
// their default source counts too.
func dropRule(rules []driver.SecurityRule, want driver.SecurityRule) ([]driver.SecurityRule, bool) {
	i := slices.IndexFunc(rules, func(r driver.SecurityRule) bool { return r.Equal(&want) })

	if i < 0 {
		defaultSource(&want)

		i = slices.IndexFunc(rules, func(r driver.SecurityRule) bool {
			defaultSource(&r)

			return r.Equal(&want)
		})
	}

	if i < 0 {
		return rules, false
	}

	return slices.Delete(rules, i, i+1), true
}

func toNSGInfo(nsg *nsgData) driver.SecurityGroupInfo {
	ingress := make([]driver.SecurityRule, len(nsg.IngressRules))
	copy(ingress, nsg.IngressRules)

	egress := make([]driver.SecurityRule, len(nsg.EgressRules))
	copy(egress, nsg.EgressRules)

	return driver.SecurityGroupInfo{
		ID:           nsg.ID,
		Name:         nsg.Name,
		Description:  nsg.Description,
		VPCID:        nsg.VCNID,
		IngressRules: ingress,
		EgressRules:  egress,
		Tags:         copyTags(nsg.Tags),
	}
}

var _ driver.PacketRules = (*Mock)(nil)

// Attach implements driver.PacketRules. The compute service names the subnet,
// the network security groups and the subnet's security lists of its instances.
func (m *Mock) Attach(_ context.Context, a *driver.Attachment) error {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if sub, ok := m.subnets.Get(a.SubnetID); ok {
		a.VPCID = sub.VCNID
	}

	return nil
}

// PacketRules returns one layer: a packet passes when a rule of any network
// security group or security list allows it.
func (m *Mock) PacketRules(_ context.Context, a *driver.Attachment) ([]driver.RuleLayer, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	layer := driver.RuleLayer{Name: "security rule", Stateful: true}

	for _, id := range a.SecurityGroupIDs {
		if nsg, ok := m.nsgs.Get(id); ok {
			info := toNSGInfo(nsg)
			layer.Rules = append(layer.Rules, driver.SecurityGroupRules(&info, nil)...)

			continue
		}

		if sl, ok := m.securityLists.Get(id); ok {
			info := toSecurityListInfo(sl)
			layer.Rules = append(layer.Rules, driver.NetworkACLRules(&info)...)
		}
	}

	return []driver.RuleLayer{layer}, nil
}

// AddNSGRules implements driver.OCINetwork.
func (m *Mock) AddNSGRules(ctx context.Context, nsgID string, rules []driver.OCINSGRule) ([]driver.OCINSGRule, error) {
	if err := checkRules(rules); err != nil {
		return nil, err
	}

	added := make([]driver.OCINSGRule, 0, len(rules))

	for i := range rules {
		rule, err := m.addNSGRule(ctx, nsgID, &rules[i])
		if err != nil {
			return nil, err
		}

		added = append(added, rule)
	}

	return added, nil
}

// RemoveNSGRules implements driver.OCINetwork.
func (m *Mock) RemoveNSGRules(ctx context.Context, nsgID string, ruleIDs []string) error {
	for _, id := range ruleIDs {
		if err := m.removeNSGRule(ctx, nsgID, id); err != nil {
			return err
		}
	}

	return nil
}

// UpdateNSGRules implements driver.OCINetwork. Every rule is checked before
// one is removed, so a refused update keeps the rules.
func (m *Mock) UpdateNSGRules(ctx context.Context, nsgID string, rules []driver.OCINSGRule) ([]driver.OCINSGRule, error) {
	if err := checkRules(rules); err != nil {
		return nil, err
	}

	info, err := m.GetNSG(ctx, nsgID)
	if err != nil {
		return nil, err
	}

	for i := range rules {
		if _, ok := findRule(info, rules[i].ID); !ok {
			return nil, cerrors.Newf(cerrors.NotFound, "security rule %q not found", rules[i].ID)
		}
	}

	updated := make([]driver.OCINSGRule, 0, len(rules))

	for i := range rules {
		if err := m.removeNSGRule(ctx, nsgID, rules[i].ID); err != nil {
			return nil, err
		}

		rule, err := m.addNSGRule(ctx, nsgID, &rules[i])
		if err != nil {
			return nil, err
		}

		updated = append(updated, rule)
	}

	return updated, nil
}

func checkRules(rules []driver.OCINSGRule) error {
	for i := range rules {
		if err := driver.ValidateSecurityRule(&rules[i].Rule); err != nil {
			return err
		}
	}

	return nil
}

func (m *Mock) addNSGRule(ctx context.Context, nsgID string, r *driver.OCINSGRule) (driver.OCINSGRule, error) {
	add, direction := m.AddIngressRule, driver.OCIDirectionIngress
	if r.Egress {
		add, direction = m.AddEgressRule, driver.OCIDirectionEgress
	}

	rule := r.Rule
	defaultSource(&rule)

	return driver.OCINSGRule{ID: driver.OCIRuleID(direction, &rule), Egress: r.Egress, Rule: rule}, add(ctx, nsgID, rule)
}

func (m *Mock) removeNSGRule(ctx context.Context, nsgID, ruleID string) error {
	info, err := m.GetNSG(ctx, nsgID)
	if err != nil {
		return err
	}

	r, ok := findRule(info, ruleID)

	switch {
	case !ok:
		return cerrors.Newf(cerrors.NotFound, "security rule %s not found in %s", ruleID, nsgID)
	case r.Egress:
		return m.RemoveEgressRule(ctx, nsgID, r.Rule)
	default:
		return m.RemoveIngressRule(ctx, nsgID, r.Rule)
	}
}

// findRule returns the rule of an NSG with the given id, ingress first.
func findRule(info *driver.SecurityGroupInfo, id string) (driver.OCINSGRule, bool) {
	for i := range info.IngressRules {
		if driver.OCIRuleID(driver.OCIDirectionIngress, &info.IngressRules[i]) == id {
			return driver.OCINSGRule{ID: id, Rule: info.IngressRules[i]}, true
		}
	}

	for i := range info.EgressRules {
		if driver.OCIRuleID(driver.OCIDirectionEgress, &info.EgressRules[i]) == id {
			return driver.OCINSGRule{ID: id, Egress: true, Rule: info.EgressRules[i]}, true
		}
	}

	return driver.OCINSGRule{}, false
}
