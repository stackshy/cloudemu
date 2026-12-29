package vnet

import (
	"context"
	"sort"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// UpsertAzureVNetPeering creates or replaces a single virtualNetworkPeerings
// sub-resource by name via an atomic read-modify-write on the stored slice,
// leaving every sibling peering on the same VNet untouched. The remote address
// space is read from the remote network, whatever the caller passes.
//
//cloudemu:operation arm
//nolint:gocritic // hugeParam: peering is a small value type; interface method signature cannot be changed.
func (m *Mock) UpsertAzureVNetPeering(
	ctx context.Context, vnetID string, peering driver.AzureVNetPeering,
) (driver.AzureVNetPeering, error) {
	vpc, ok := m.vpcs.Get(vnetID)
	if !ok {
		return driver.AzureVNetPeering{}, cerrors.Newf(cerrors.NotFound, "virtual network %q not found", vnetID)
	}

	remote, err := m.peeringRemote(vnetID, peering.RemoteVirtualNetworkID)
	if err != nil {
		return driver.AzureVNetPeering{}, err
	}

	peering.RemoteAddressSpace = m.addressSpace(ctx, remote)

	// Peered VNets cannot share address space.
	if overlap := driver.OverlappingAzurePrefixes(m.addressSpace(ctx, vpc), peering.RemoteAddressSpace); len(overlap) > 0 {
		return driver.AzureVNetPeering{}, cerrors.NewReason(cerrors.InvalidArgument, driver.AzureReasonVnetAddressSpacesOverlap,
			"virtual networks cannot be peered because their address spaces overlap: "+strings.Join(overlap, ", ")).
			WithDetails(driver.AzureOverlappingPrefixes{Prefixes: overlap})
	}

	// Ensure the key exists so the Update below always finds it: a VNet's
	// first peering has nothing to read-modify-write yet.
	m.azureVNetPeerings.SetIfAbsent(vnetID, nil)

	m.azureVNetPeerings.Update(vnetID, func(peerings []driver.AzureVNetPeering) []driver.AzureVNetPeering {
		out := append([]driver.AzureVNetPeering(nil), peerings...)

		for i := range out {
			if out[i].Name == peering.Name {
				out[i] = peering
				return out
			}
		}

		return append(out, peering)
	})

	return peering, nil
}

// peeringRemote returns the virtual network a peering points at, by its ARM id
// or by the driver id a library caller holds.
func (m *Mock) peeringRemote(vnetID, remoteID string) (*vpcData, error) {
	if remoteID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "remoteVirtualNetwork is required")
	}

	ref, parsed := driver.ParseAzureResourceID(remoteID)
	if (!parsed || ref.Type != typeVirtualNetworks) && !m.vpcs.Has(remoteID) {
		return nil, cerrors.New(cerrors.InvalidArgument, "malformed remoteVirtualNetwork id")
	}

	remote, ok := m.vnetByID(remoteID)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "virtualNetwork %s not found", ref.Name)
	}

	if remote.ID == vnetID {
		return nil, cerrors.New(cerrors.InvalidArgument, "a virtual network cannot peer with itself")
	}

	return remote, nil
}

// GetAzureVNetPeering returns one stored peering by name.
func (m *Mock) GetAzureVNetPeering(_ context.Context, vnetID, peeringName string) (driver.AzureVNetPeering, bool) {
	peerings, ok := m.azureVNetPeerings.Get(vnetID)
	if !ok {
		return driver.AzureVNetPeering{}, false
	}

	for _, p := range peerings {
		if p.Name == peeringName {
			return p, true
		}
	}

	return driver.AzureVNetPeering{}, false
}

// ListAzureVNetPeerings returns every peering stored for a VNet, ordered by
// name: map iteration order is random and real ARM returns a deterministic
// list ordering.
func (m *Mock) ListAzureVNetPeerings(_ context.Context, vnetID string) []driver.AzureVNetPeering {
	peerings, ok := m.azureVNetPeerings.Get(vnetID)
	if !ok {
		return nil
	}

	out := append([]driver.AzureVNetPeering(nil), peerings...)

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out
}

// DeleteAzureVNetPeering removes a single peering by name via an atomic
// read-modify-write, leaving every sibling peering untouched.
//
//cloudemu:operation arm
func (m *Mock) DeleteAzureVNetPeering(ctx context.Context, vnetID, peeringName string) (err error) {
	defer m.Extensions().DeletedID(ctx, &err, containers.ChildID(m.vnetID(ctx, vnetID), "virtualNetworkPeerings", peeringName))

	if !m.vpcs.Has(vnetID) {
		return cerrors.Newf(cerrors.NotFound, "virtual network %q not found", vnetID)
	}

	missing := false

	ok := m.azureVNetPeerings.Update(vnetID, func(peerings []driver.AzureVNetPeering) []driver.AzureVNetPeering {
		idx := -1

		for i := range peerings {
			if peerings[i].Name == peeringName {
				idx = i
				break
			}
		}

		if idx == -1 {
			missing = true
			return peerings
		}

		return append(append([]driver.AzureVNetPeering(nil), peerings[:idx]...), peerings[idx+1:]...)
	})

	if !ok || missing {
		return cerrors.Newf(cerrors.NotFound, "virtual network peering %q not found", peeringName)
	}

	return nil
}

// SetAzureVNetPeeringState atomically updates just the peeringState field of
// one stored peering via a read-modify-write, used to sync the reciprocal
// side of a two-way peering without clobbering its other properties.
func (m *Mock) SetAzureVNetPeeringState(_ context.Context, vnetID, peeringName, state string) error {
	if !m.vpcs.Has(vnetID) {
		return cerrors.Newf(cerrors.NotFound, "virtual network %q not found", vnetID)
	}

	missing := false

	ok := m.azureVNetPeerings.Update(vnetID, func(peerings []driver.AzureVNetPeering) []driver.AzureVNetPeering {
		out := append([]driver.AzureVNetPeering(nil), peerings...)

		for i := range out {
			if out[i].Name == peeringName {
				out[i].PeeringState = state
				return out
			}
		}

		missing = true

		return out
	})

	if !ok || missing {
		return cerrors.Newf(cerrors.NotFound, "virtual network peering %q not found", peeringName)
	}

	return nil
}
