package vpc

import (
	"cmp"
	"context"
	"encoding/json"
	"path"

	"github.com/stackshy/cloudemu/v2/internal/computeop"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

func (m *Mock) operation(ctx context.Context, c computeop.Change) (opdriver.Start, bool) { //nolint:gocritic // passed on as is
	return computeop.Describe(ctx, m.opts.Clock.Now(), c)
}

func (m *Mock) networkOperation(ctx context.Context, id, opType string) (opdriver.Start, bool) {
	c := computeop.Change{Scope: computeop.ScopeGlobal, Collection: "networks", TargetID: idgen.GCPNumericID(id), Type: opType}

	if v, ok := m.vpcs.Get(id); ok {
		c.Project, c.Name = m.ownerOf(v.Tags), cmp.Or(v.Tags[NetworkNameTag], path.Base(id))
	}

	return m.operation(ctx, c)
}

func (m *Mock) namedNetworkOperation(ctx context.Context, project, network, opType string) (opdriver.Start, bool) {
	return m.operation(ctx, computeop.Change{
		Project: project, Scope: computeop.ScopeGlobal, Collection: "networks", Name: network, Type: opType,
	})
}

func (m *Mock) subnetOperation(ctx context.Context, id, opType string) (opdriver.Start, bool) {
	c := computeop.Change{Collection: "subnetworks", TargetID: idgen.GCPNumericID(id), Type: opType}

	if s, ok := m.subnets.Get(id); ok {
		c.Project, c.Scope = m.ownerOf(s.Tags), "regions/"+cmp.Or(s.AvailabilityZone, m.opts.Region)
		c.Name = cmp.Or(s.Tags[subnetNameTag], path.Base(id))
	}

	return m.operation(ctx, c)
}

func (m *Mock) firewallOperation(ctx context.Context, id, opType string) (opdriver.Start, bool) {
	c := computeop.Change{Scope: computeop.ScopeGlobal, Collection: "firewalls", TargetID: idgen.GCPNumericID(id), Type: opType}

	if sg, ok := m.securityGroups.Get(id); ok {
		c.Project, c.Name = m.ownerOf(sg.Tags), cmp.Or(sg.Name, path.Base(id))
	}

	return m.operation(ctx, c)
}

func (m *Mock) addressOperation(ctx context.Context, project, location, name, opType string) (opdriver.Start, bool) {
	return m.operation(ctx, computeop.Change{
		Project: project, Scope: computeop.ScopeOf(location), Collection: "addresses", Name: name, Type: opType,
	})
}

func (m *Mock) netOperation(ctx context.Context, key driver.GCPNetKey, opType string) (opdriver.Start, bool) {
	c := computeop.Change{
		Project: key.Project, Scope: computeop.ScopeOf(key.Scope), Collection: key.Collection, Name: key.Name, Type: opType,
	}

	rec, found := m.netResources.Get(netStoreKey(key))
	if found {
		c.TargetID = rec.ID
	}

	if key.Scope == driver.GCPScopeOrganization {
		c.Scope, c.TargetID = computeop.ScopeOrganization, key.Name

		if found {
			c.NamePrefix = "org-" + path.Base(parentOf(rec.Body)) + "-"
		}
	}

	return m.operation(ctx, c)
}

// parentOf is the node a hierarchical policy belongs to, "organizations/1".
func parentOf(policy json.RawMessage) string {
	obj, err := decodeObject(policy)
	if err != nil {
		return ""
	}

	return str(obj, "parent")
}

func ruleVerb(firewall, mirroring string, isMirroring bool) string {
	if isMirroring {
		return mirroring
	}

	return firewall
}

//nolint:gocritic // the signature of the method it describes
func (m *Mock) createVPCOperation(ctx context.Context, _ driver.VPCConfig, out *driver.VPCInfo) (opdriver.Start, bool) {
	return m.networkOperation(ctx, out.ID, "insert")
}

func (m *Mock) deleteVPCOperation(ctx context.Context, id string) (opdriver.Start, bool) {
	return m.networkOperation(ctx, id, "delete")
}

func (m *Mock) updateVPCTagsOperation(ctx context.Context, id string, _ map[string]string) (opdriver.Start, bool) {
	return m.networkOperation(ctx, id, "patch")
}

func (m *Mock) removeVPCTagsOperation(ctx context.Context, id string, _ []string) (opdriver.Start, bool) {
	return m.networkOperation(ctx, id, "patch")
}

//nolint:gocritic // the signature of the method it describes
func (m *Mock) createSubnetOperation(ctx context.Context, _ driver.SubnetConfig, out *driver.SubnetInfo) (opdriver.Start, bool) {
	return m.subnetOperation(ctx, out.ID, "insert")
}

func (m *Mock) deleteSubnetOperation(ctx context.Context, id string) (opdriver.Start, bool) {
	return m.subnetOperation(ctx, id, "delete")
}

func (m *Mock) updateSubnetTagsOperation(ctx context.Context, id string, _ map[string]string) (opdriver.Start, bool) {
	return m.subnetOperation(ctx, id, "patch")
}

func (m *Mock) removeSubnetTagsOperation(ctx context.Context, id string, _ []string) (opdriver.Start, bool) {
	return m.subnetOperation(ctx, id, "patch")
}

//nolint:gocritic // the signature of the method it describes
func (m *Mock) patchGCPSubnetOperation(ctx context.Context, id string, _ driver.GCPSubnetPatch) (opdriver.Start, bool) {
	return m.subnetOperation(ctx, id, "patch")
}

func (m *Mock) createSecurityGroupOperation(
	ctx context.Context, _ driver.SecurityGroupConfig, out *driver.SecurityGroupInfo,
) (opdriver.Start, bool) {
	return m.firewallOperation(ctx, out.ID, "insert")
}

func (m *Mock) deleteSecurityGroupOperation(ctx context.Context, id string) (opdriver.Start, bool) {
	return m.firewallOperation(ctx, id, "delete")
}

func (m *Mock) updateSecurityGroupTagsOperation(ctx context.Context, id string, _ map[string]string) (opdriver.Start, bool) {
	return m.firewallOperation(ctx, id, "patch")
}

func (m *Mock) removeSecurityGroupTagsOperation(ctx context.Context, id string, _ []string) (opdriver.Start, bool) {
	return m.firewallOperation(ctx, id, "patch")
}

func (m *Mock) addGCPPeeringOperation(
	ctx context.Context, project string, network string, _ *driver.GCPNetworkPeering,
) (opdriver.Start, bool) {
	return m.namedNetworkOperation(ctx, project, network, "addPeering")
}

func (m *Mock) removeGCPPeeringOperation(ctx context.Context, project string, network string, _ string) (opdriver.Start, bool) {
	return m.namedNetworkOperation(ctx, project, network, "removePeering")
}

func (m *Mock) updateGCPPeeringOperation(
	ctx context.Context, project string, network string, _ *driver.GCPNetworkPeering,
) (opdriver.Start, bool) {
	return m.namedNetworkOperation(ctx, project, network, "updatePeering")
}

//nolint:gocritic // the signature of the method it describes
func (m *Mock) insertGCPAddressOperation(ctx context.Context, addr driver.GCPAddress) (opdriver.Start, bool) {
	return m.addressOperation(ctx, addr.Project, addr.Scope, addr.Name, "insert")
}

func (m *Mock) deleteGCPAddressOperation(ctx context.Context, project string, addrScope string, name string) (opdriver.Start, bool) {
	return m.addressOperation(ctx, project, addrScope, name, "delete")
}

func (m *Mock) setGCPAddressLabelsOperation(
	ctx context.Context, project string, scope string, name string, _ map[string]string, _ string,
) (opdriver.Start, bool) {
	return m.addressOperation(ctx, project, scope, name, "setLabels")
}

func (m *Mock) createGCPNetResourceOperation(
	ctx context.Context, _ driver.GCPNetKey, _ json.RawMessage, out *driver.GCPNetResource,
) (opdriver.Start, bool) {
	return m.netOperation(ctx, out.GCPNetKey, "insert")
}

//nolint:gocritic // the signature of the method it describes
func (m *Mock) putGCPNetResourceOperation(ctx context.Context, key driver.GCPNetKey, _ json.RawMessage) (opdriver.Start, bool) {
	return m.netOperation(ctx, key, "update")
}

func (m *Mock) patchGCPNetResourceOperation(
	ctx context.Context, key driver.GCPNetKey, patch json.RawMessage, _ *driver.GCPNetResource,
) (opdriver.Start, bool) {
	return m.netOperation(ctx, key, "patch")
}

//nolint:gocritic // the signature of the method it describes
func (m *Mock) deleteGCPNetResourceOperation(ctx context.Context, key driver.GCPNetKey) (opdriver.Start, bool) {
	return m.netOperation(ctx, key, "delete")
}

func (m *Mock) setGCPNetResourceLabelsOperation(
	ctx context.Context, key driver.GCPNetKey, _ map[string]string, _ string,
) (opdriver.Start, bool) {
	return m.netOperation(ctx, key, "setLabels")
}

//nolint:gocritic // the signature of the method it describes
func (m *Mock) addGCPPolicyRuleOperation(ctx context.Context, ref driver.GCPPolicyRuleRef, _ json.RawMessage) (opdriver.Start, bool) {
	return m.netOperation(ctx, ref.Policy, ruleVerb("addRule", "addPacketMirroringRule", ref.Mirroring))
}

//nolint:gocritic // the signature of the method it describes
func (m *Mock) patchGCPPolicyRuleOperation(ctx context.Context, ref driver.GCPPolicyRuleRef, _ json.RawMessage) (opdriver.Start, bool) {
	return m.netOperation(ctx, ref.Policy, ruleVerb("patchRule", "patchPacketMirroringRule", ref.Mirroring))
}

//nolint:gocritic // the signature of the method it describes
func (m *Mock) removeGCPPolicyRuleOperation(ctx context.Context, ref driver.GCPPolicyRuleRef) (opdriver.Start, bool) {
	return m.netOperation(ctx, ref.Policy, ruleVerb("removeRule", "removePacketMirroringRule", ref.Mirroring))
}

//nolint:gocritic // the signature of the method it describes
func (m *Mock) cloneGCPPolicyRulesOperation(ctx context.Context, dst driver.GCPNetKey, _ driver.GCPNetKey) (opdriver.Start, bool) {
	return m.netOperation(ctx, dst, "cloneRules")
}

func (m *Mock) addGCPPolicyAssociationOperation(
	ctx context.Context, key driver.GCPNetKey, _ json.RawMessage, _ bool,
) (opdriver.Start, bool) {
	return m.netOperation(ctx, key, "addAssociation")
}

//nolint:gocritic // the signature of the method it describes
func (m *Mock) removeGCPPolicyAssociationOperation(ctx context.Context, key driver.GCPNetKey, _ string) (opdriver.Start, bool) {
	return m.netOperation(ctx, key, "removeAssociation")
}

//nolint:gocritic // the signature of the method it describes
func (m *Mock) moveGCPFirewallPolicyOperation(ctx context.Context, key driver.GCPNetKey, _ string) (opdriver.Start, bool) {
	return m.netOperation(ctx, key, "move")
}
