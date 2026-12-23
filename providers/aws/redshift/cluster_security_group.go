package redshift

import (
	"context"
	"net"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

const (
	maxGroupNameLen = 255
	// defaultSecurityGroup is the cluster security group every account has. It
	// can take rules but cannot be created or deleted.
	defaultSecurityGroup = "default"
	// ingressAuthorized is the status of an applied ingress rule.
	ingressAuthorized = "authorized"
)

// ClusterSecurityGroup is a cluster security group: the legacy access list for
// clusters outside a VPC.
type ClusterSecurityGroup struct {
	Name              string
	Description       string
	IPRanges          []IPRange
	EC2SecurityGroups []EC2SecurityGroup
	// Tags is filled from the ARN-keyed tag store on read and never stored.
	Tags map[string]string `json:"-"`
}

// IPRange is an ingress rule for a CIDR block.
type IPRange struct {
	CIDRIP string
	Status string
}

// EC2SecurityGroup is an ingress rule for an EC2 security group.
type EC2SecurityGroup struct {
	Name    string
	OwnerID string
	Status  string
}

// IngressRule names one ingress rule: a CIDR block, or an EC2 security group
// with its owner account.
type IngressRule struct {
	CIDRIP                  string
	EC2SecurityGroupName    string
	EC2SecurityGroupOwnerID string
}

func newSecurityGroupStore() *memstore.Store[ClusterSecurityGroup] {
	s := memstore.New[ClusterSecurityGroup]()
	s.Set(defaultSecurityGroup, defaultGroup())

	return s
}

func defaultGroup() ClusterSecurityGroup {
	return ClusterSecurityGroup{Name: defaultSecurityGroup, Description: defaultSecurityGroup}
}

func (m *Mock) securityGroupARN(name string) string {
	return idgen.AWSARN("redshift", m.opts.Region, m.opts.AccountID, "securitygroup:"+name)
}

func errSecurityGroupNotFound(name string) error {
	return newFault(cerrors.NotFound, "ClusterSecurityGroupNotFound", "cluster security group %q not found", name)
}

// CreateClusterSecurityGroup creates a group with no ingress rules. The name is
// stored in lowercase.
func (m *Mock) CreateClusterSecurityGroup(
	ctx context.Context, name, description string, tags map[string]string,
) (*ClusterSecurityGroup, error) {
	defer m.flushEvents(ctx)

	name = strings.ToLower(name)

	if name == "" || len(name) > maxGroupNameLen || !nameChars(name) || name == defaultSecurityGroup {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"invalid ClusterSecurityGroupName %q: use 1 to %d letters, digits or hyphens, and not \"Default\"", name, maxGroupNameLen)
	}

	if description == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "Description is required")
	}

	if err := validateTags(nil, tags); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.securityGroups.Has(name) {
		return nil, newFault(cerrors.AlreadyExists, "ClusterSecurityGroupAlreadyExists",
			"cluster security group %q already exists", name)
	}

	sg := ClusterSecurityGroup{Name: name, Description: description}
	m.securityGroups.Set(name, sg)
	m.setTagsLocked(m.securityGroupARN(name), tags)
	m.recordEvent(evSecurityGroupCreated, name, name)

	return m.readSecurityGroupLocked(&sg), nil
}

// DescribeClusterSecurityGroups returns the named group, or all of them sorted
// by name when name is empty.
func (m *Mock) DescribeClusterSecurityGroups(_ context.Context, name string) ([]ClusterSecurityGroup, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	groups := m.securityGroups.SortedValues()

	if name != "" {
		sg, ok := m.securityGroups.Get(strings.ToLower(name))
		if !ok {
			return nil, errSecurityGroupNotFound(name)
		}

		groups = []ClusterSecurityGroup{sg}
	}

	for i := range groups {
		groups[i] = *m.readSecurityGroupLocked(&groups[i])
	}

	return groups, nil
}

// DeleteClusterSecurityGroup deletes a group no cluster uses. The default group
// cannot be deleted.
func (m *Mock) DeleteClusterSecurityGroup(ctx context.Context, name string) error {
	defer m.flushEvents(ctx)

	name = strings.ToLower(name)

	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.securityGroups.Has(name) {
		return errSecurityGroupNotFound(name)
	}

	inUse := m.clusters.Any(func(_ string, c rdbdriver.Cluster) bool {
		return slices.ContainsFunc(c.ClusterSecurityGroups, func(g string) bool { return strings.EqualFold(g, name) })
	})

	if inUse || name == defaultSecurityGroup {
		return newFault(cerrors.FailedPrecondition, "InvalidClusterSecurityGroupState",
			"cluster security group %q is in use or is the default group and cannot be deleted", name)
	}

	m.securityGroups.Delete(name)
	delete(m.tagsByARN, m.securityGroupARN(name))
	m.recordEvent(evSecurityGroupDeleted, name, name)

	return nil
}

// AuthorizeClusterSecurityGroupIngress adds an ingress rule to a group.
func (m *Mock) AuthorizeClusterSecurityGroupIngress(
	ctx context.Context, name string, rule IngressRule,
) (*ClusterSecurityGroup, error) {
	return m.changeIngress(ctx, name, rule, func(sg *ClusterSecurityGroup, index int) error {
		if index >= 0 {
			return newFault(cerrors.AlreadyExists, "AuthorizationAlreadyExists",
				"the CIDR block or EC2 security group is already authorized for cluster security group %q", sg.Name)
		}

		if rule.CIDRIP != "" {
			sg.IPRanges = append(sg.IPRanges, IPRange{CIDRIP: rule.CIDRIP, Status: ingressAuthorized})
		} else {
			sg.EC2SecurityGroups = append(sg.EC2SecurityGroups, EC2SecurityGroup{
				Name: rule.EC2SecurityGroupName, OwnerID: rule.EC2SecurityGroupOwnerID, Status: ingressAuthorized,
			})
		}

		return nil
	})
}

// RevokeClusterSecurityGroupIngress removes an ingress rule from a group.
func (m *Mock) RevokeClusterSecurityGroupIngress(
	ctx context.Context, name string, rule IngressRule,
) (*ClusterSecurityGroup, error) {
	return m.changeIngress(ctx, name, rule, func(sg *ClusterSecurityGroup, index int) error {
		if index < 0 {
			return newFault(cerrors.NotFound, "AuthorizationNotFound",
				"the CIDR block or EC2 security group is not authorized for cluster security group %q", sg.Name)
		}

		if rule.CIDRIP != "" {
			sg.IPRanges = slices.Delete(sg.IPRanges, index, index+1)
		} else {
			sg.EC2SecurityGroups = slices.Delete(sg.EC2SecurityGroups, index, index+1)
		}

		return nil
	})
}

// changeIngress finds the group and the position of the rule in it (-1 when it
// is not there), applies change to a copy, and stores the result.
func (m *Mock) changeIngress(
	ctx context.Context, name string, rule IngressRule, change func(sg *ClusterSecurityGroup, index int) error,
) (*ClusterSecurityGroup, error) {
	defer m.flushEvents(ctx)

	if err := validateIngressRule(&rule); err != nil {
		return nil, err
	}

	name = strings.ToLower(name)

	m.mu.Lock()
	defer m.mu.Unlock()

	stored, ok := m.securityGroups.Get(name)
	if !ok {
		return nil, errSecurityGroupNotFound(name)
	}

	sg := cloneSecurityGroup(&stored)
	if err := change(&sg, ingressIndex(&sg, &rule)); err != nil {
		return nil, err
	}

	m.securityGroups.Set(name, sg)
	m.recordEvent(evSecurityGroupModified, name, name)

	return m.readSecurityGroupLocked(&sg), nil
}

func ingressIndex(sg *ClusterSecurityGroup, rule *IngressRule) int {
	if rule.CIDRIP != "" {
		return slices.IndexFunc(sg.IPRanges, func(r IPRange) bool { return r.CIDRIP == rule.CIDRIP })
	}

	return slices.IndexFunc(sg.EC2SecurityGroups, func(g EC2SecurityGroup) bool {
		return g.Name == rule.EC2SecurityGroupName && g.OwnerID == rule.EC2SecurityGroupOwnerID
	})
}

func validateIngressRule(rule *IngressRule) error {
	hasEC2 := rule.EC2SecurityGroupName != "" || rule.EC2SecurityGroupOwnerID != ""

	if rule.CIDRIP != "" {
		if hasEC2 {
			return rdbdriver.NewParameterCombinationError("CIDRIP cannot be combined with an EC2 security group")
		}

		if _, _, err := net.ParseCIDR(rule.CIDRIP); err != nil {
			return cerrors.Newf(cerrors.InvalidArgument, "invalid CIDRIP %q", rule.CIDRIP)
		}

		return nil
	}

	if rule.EC2SecurityGroupName == "" || rule.EC2SecurityGroupOwnerID == "" {
		return rdbdriver.NewParameterCombinationError(
			"specify CIDRIP, or both EC2SecurityGroupName and EC2SecurityGroupOwnerId")
	}

	return nil
}

// requireSecurityGroupsLocked checks that every group a cluster asks for
// exists. The caller holds m.mu.
func (m *Mock) requireSecurityGroupsLocked(names []string) error {
	for _, name := range names {
		if !m.securityGroups.Has(strings.ToLower(name)) {
			return errSecurityGroupNotFound(name)
		}
	}

	return nil
}

// readSecurityGroupLocked returns an independent copy with its tags. The
// caller holds m.mu.
func (m *Mock) readSecurityGroupLocked(sg *ClusterSecurityGroup) *ClusterSecurityGroup {
	out := cloneSecurityGroup(sg)
	out.Tags = m.tagsLocked(m.securityGroupARN(sg.Name))

	return &out
}

func cloneSecurityGroup(in *ClusterSecurityGroup) ClusterSecurityGroup {
	sg := *in
	sg.IPRanges = slices.Clone(sg.IPRanges)
	sg.EC2SecurityGroups = slices.Clone(sg.EC2SecurityGroups)

	return sg
}
