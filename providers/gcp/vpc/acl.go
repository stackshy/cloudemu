package vpc

import (
	"context"
	"sort"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// Default ACL rule constants.
const (
	defaultACLRuleNumber = 100
	allTrafficProtocol   = "-1"
	allTrafficCIDR       = "0.0.0.0/0"
	actionAllow          = "allow"
)

type networkACLData struct {
	ID        string
	VPCID     string
	Rules     []driver.NetworkACLRule
	Tags      map[string]string
	IsDefault bool
}

// CreateNetworkACL creates a firewall policy for the specified VPC network.
func (m *Mock) CreateNetworkACL(
	_ context.Context, vpcID string, tags map[string]string,
) (*driver.NetworkACL, error) {
	if vpcID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "VPC ID is required")
	}

	if !m.vpcs.Has(vpcID) {
		return nil, cerrors.Newf(cerrors.NotFound, "VPC %q not found", vpcID)
	}

	id := idgen.GCPID(m.opts.ProjectID, "firewallPolicies", idgen.GenerateID("acl-"))
	acl := &networkACLData{
		ID:        id,
		VPCID:     vpcID,
		Rules:     defaultACLRules(),
		Tags:      copyTags(tags),
		IsDefault: false,
	}
	m.networkACLs.Set(id, acl)

	info := toNetworkACLInfo(acl)

	return &info, nil
}

// defaultACLRules returns the default allow-all rules for a new ACL.
func defaultACLRules() []driver.NetworkACLRule {
	return []driver.NetworkACLRule{
		{
			RuleNumber: defaultACLRuleNumber,
			Protocol:   allTrafficProtocol,
			Action:     actionAllow,
			CIDR:       allTrafficCIDR,
			Egress:     false,
		},
		{
			RuleNumber: defaultACLRuleNumber,
			Protocol:   allTrafficProtocol,
			Action:     actionAllow,
			CIDR:       allTrafficCIDR,
			Egress:     true,
		},
	}
}

// DeleteNetworkACL deletes the firewall policy with the given ID.
func (m *Mock) DeleteNetworkACL(_ context.Context, id string) error {
	acl, ok := m.networkACLs.Get(id)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "firewall policy %q not found", id)
	}

	if acl.IsDefault {
		return cerrors.Newf(cerrors.FailedPrecondition, "cannot delete default firewall policy %q", id)
	}

	m.networkACLs.Delete(id)

	return nil
}

// DescribeNetworkACLs returns firewall policies matching the given IDs, or all if empty.
func (m *Mock) DescribeNetworkACLs(_ context.Context, ids []string) ([]driver.NetworkACL, error) {
	return describeResources(m.networkACLs, ids, toNetworkACLInfo), nil
}

// AddNetworkACLRule adds a rule to the specified firewall policy, keeping rules sorted.
func (m *Mock) AddNetworkACLRule(_ context.Context, aclID string, rule *driver.NetworkACLRule) error {
	found, err := m.networkACLs.Mutate(aclID, func(p **networkACLData) error {
		acl := *p

		acl.Rules = append(acl.Rules, *rule)
		sort.Slice(acl.Rules, func(i, j int) bool {
			return acl.Rules[i].RuleNumber < acl.Rules[j].RuleNumber
		})

		return nil
	})
	if !found {
		return cerrors.Newf(cerrors.NotFound, "firewall policy %q not found", aclID)
	}

	return err
}

// RemoveNetworkACLRule removes a rule by rule number and direction.
func (m *Mock) RemoveNetworkACLRule(
	_ context.Context, aclID string, ruleNumber int, egress bool,
) error {
	found, err := m.networkACLs.Mutate(aclID, func(p **networkACLData) error {
		acl := *p

		for i, r := range acl.Rules {
			if r.RuleNumber == ruleNumber && r.Egress == egress {
				acl.Rules = append(acl.Rules[:i], acl.Rules[i+1:]...)
				return nil
			}
		}

		return cerrors.Newf(cerrors.NotFound,
			"rule %d not found in firewall policy %q", ruleNumber, aclID)
	})
	if !found {
		return cerrors.Newf(cerrors.NotFound, "firewall policy %q not found", aclID)
	}

	return err
}

func toNetworkACLInfo(acl *networkACLData) driver.NetworkACL {
	rules := make([]driver.NetworkACLRule, len(acl.Rules))
	copy(rules, acl.Rules)

	return driver.NetworkACL{
		ID:        acl.ID,
		VPCID:     acl.VPCID,
		Rules:     rules,
		Tags:      copyTags(acl.Tags),
		IsDefault: acl.IsDefault,
	}
}
