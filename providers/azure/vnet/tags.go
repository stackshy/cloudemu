package vnet

import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// ReplaceTags implements driver.AzureNetworkTagReplacer: the ARM UpdateTags
// PATCH, which sets a resource's tags wholesale. Each kind swaps in a copy with
// the new tags in one store update, so concurrent PATCHes apply in some order,
// a resource deleted meanwhile is NotFound rather than re-created, and the
// wire-internal anchor tags survive.
func (m *Mock) ReplaceTags(ctx context.Context, kind, id string, tags map[string]string) error {
	switch kind {
	case driver.AzureTagKindVirtualNetworks, driver.AzureTagKindSecurityGroups,
		driver.AzureTagKindNATGateways, driver.AzureTagKindPublicIPAddresses:
		return m.replaceAnchoredTags(kind, id, tags)
	case driver.AzureTagKindRouteTables:
		return m.replaceRouteTableTags(id, tags)
	case driver.AzureTagKindNetworkInterfaces:
		rg, name := splitTagID(id)
		return m.ReplaceNetworkInterfaceTags(ctx, rg, name, userTags(tags))
	}

	return m.replaceKeyedTags(ctx, kind, id, userTags(tags))
}

// replaceAnchoredTags replaces the tags of a resource that carries anchor
// tags: the stored anchors are kept and the caller's reserved keys dropped,
// both read and written in the same store update.
func (m *Mock) replaceAnchoredTags(kind, id string, tags map[string]string) error {
	var found bool

	switch kind {
	case driver.AzureTagKindVirtualNetworks:
		found = m.vpcs.Update(id, func(v *vpcData) *vpcData {
			cp := *v
			cp.Tags = copyTags(withAnchors(v.Tags, tags))

			return &cp
		})
	case driver.AzureTagKindSecurityGroups:
		found = m.securityGroups.Update(id, func(sg *sgData) *sgData {
			cp := *sg
			cp.Tags = copyTags(withAnchors(sg.Tags, tags))

			return &cp
		})
	case driver.AzureTagKindNATGateways:
		found = m.natGateways.Update(id, func(n *natGatewayData) *natGatewayData {
			cp := *n
			cp.Tags = copyTags(withAnchors(n.Tags, tags))

			return &cp
		})
	default:
		found = m.eips.Update(id, func(e *eipData) *eipData {
			cp := *e
			cp.Tags = copyTags(withAnchors(e.Tags, tags))

			return &cp
		})
	}

	if !found {
		return cerrors.Newf(cerrors.NotFound, "%s %q not found", kind, id)
	}

	return nil
}

// replaceRouteTableTags sets a route table's tags, which live in its Azure
// metadata. A table created without metadata gets metadata holding the tags.
func (m *Mock) replaceRouteTableTags(id string, tags map[string]string) error {
	tags = userTags(tags)

	set := func(meta driver.AzureRouteTableMetadata) driver.AzureRouteTableMetadata {
		meta = cloneRouteTableMeta(meta)
		meta.Tags = tags

		return meta
	}

	for {
		if m.azureRouteTableMeta.Update(id, set) {
			return nil
		}

		if !m.routeTables.Has(id) {
			return cerrors.Newf(cerrors.NotFound, "route table %q not found", id)
		}

		if m.azureRouteTableMeta.SetIfAbsent(id, set(driver.AzureRouteTableMetadata{})) {
			return nil
		}
	}
}

// replaceKeyedTags sets the tags of a resource keyed by resource group and
// name. tags is the caller's fresh copy.
func (m *Mock) replaceKeyedTags(ctx context.Context, kind, id string, tags map[string]string) error {
	rg, name := splitTagID(id)

	var found bool

	switch kind {
	case driver.AzureTagKindApplicationSecurityGroups:
		key := asgKey(m.subOf(ctx, m.azureASGs, groupKey(rg, name)), rg, name)
		found = m.azureASGs.Update(key, func(asg driver.AzureApplicationSecurityGroup) driver.AzureApplicationSecurityGroup {
			asg = cloneASG(asg)
			asg.Tags = tags

			return asg
		})
	case driver.AzureTagKindVirtualNetworkGateways:
		key := gatewayKey(m.subOf(ctx, m.azureVNGateways, groupKey(rg, name)), rg, name)
		found = m.azureVNGateways.Update(key, func(gw driver.AzureVirtualNetworkGateway) driver.AzureVirtualNetworkGateway {
			gw = cloneVNG(gw)
			gw.Tags = tags

			return gw
		})
	case driver.AzureTagKindLocalNetworkGateways:
		key := gatewayKey(m.subOf(ctx, m.azureLNGateways, groupKey(rg, name)), rg, name)
		found = m.azureLNGateways.Update(key, func(gw driver.AzureLocalNetworkGateway) driver.AzureLocalNetworkGateway {
			gw = cloneLNG(gw)
			gw.Tags = tags

			return gw
		})
	case driver.AzureTagKindConnections:
		found = m.azureGWConnections.Update(gatewayKey(m.subOf(ctx, m.azureGWConnections, groupKey(rg, name)), rg, name),
			func(c driver.AzureVirtualNetworkGatewayConnection) driver.AzureVirtualNetworkGatewayConnection {
				c = cloneConn(c)
				c.Tags = tags

				return c
			})
	case driver.AzureTagKindPublicIPPrefixes:
		key := prefixKey(m.subOf(ctx, m.azurePrefixes, groupKey(rg, name)), rg, name)
		found = m.azurePrefixes.Update(key, func(p driver.AzurePublicIPPrefix) driver.AzurePublicIPPrefix {
			p = clonePrefix(p)
			p.Tags = tags

			return p
		})
	default:
		if !knownNetResourceType(kind) {
			return cerrors.Newf(cerrors.InvalidArgument, "resource type %q has no tags to replace", kind)
		}

		key := netResourceKey(m.netSub(ctx, kind, rg, name), kind, rg, name)
		found = m.azureNetResources.Update(key, func(res driver.AzureNetworkResource) driver.AzureNetworkResource {
			res = cloneNetResource(res)
			res.Tags = tags

			return res
		})
	}

	if !found {
		return cerrors.Newf(cerrors.NotFound, "%s %q not found", kind, name)
	}

	return nil
}

// splitTagID splits a "{resourceGroup}/{name}" ReplaceTags id.
func splitTagID(id string) (resourceGroup, name string) {
	resourceGroup, name, _ = strings.Cut(id, "/")
	return resourceGroup, name
}

// userTags is the stored form of a replacement set: nil when it is empty.
func userTags(tags map[string]string) map[string]string {
	if len(tags) == 0 {
		return nil
	}

	return copyTags(tags)
}

// withAnchors is the replacement set with the caller's reserved keys dropped
// and the stored anchor tags kept, so the resource stays resolvable by
// resource group and name. It is nil when nothing remains.
func withAnchors(stored, replacement map[string]string) map[string]string {
	out := make(map[string]string, len(stored)+len(replacement))

	for k, v := range replacement {
		if !strings.HasPrefix(k, driver.AzureInternalTagPrefix) {
			out[k] = v
		}
	}

	for k, v := range stored {
		if strings.HasPrefix(k, driver.AzureInternalTagPrefix) {
			out[k] = v
		}
	}

	if len(out) == 0 {
		return nil
	}

	return out
}
