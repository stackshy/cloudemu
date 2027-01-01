package virtualmachines

import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	networkProvider = "Microsoft.Network"
	nicType         = "networkInterfaces"
)

// NetworkLookup is what the VM lifecycle needs of the networking provider: the
// network interfaces a VM names must exist, and each reports the VM it is
// attached to in properties.virtualMachine. It is nil until SetNetworkLookup.
type NetworkLookup interface {
	GetNetworkInterface(ctx context.Context, resourceGroup, name string) (*netdriver.AzureNIC, error)
	// AttachNetworkInterface associates the NIC (resourceGroup, name) with
	// vmID, the ARM resource id of the owning VM. It must fail when the NIC is
	// already attached to a different VM (a NIC attaches to only one VM at a
	// time) and succeed idempotently when it is already attached to vmID.
	AttachNetworkInterface(ctx context.Context, resourceGroup, name, vmID string) error
	// DetachNetworkInterface clears the NIC's back-reference, but only when it
	// currently points at vmID; detaching a NIC that points elsewhere (or
	// isn't attached) is a no-op.
	DetachNetworkInterface(ctx context.Context, resourceGroup, name, vmID string) error
}

// SetNetworkLookup wires the networking provider in. Without it the network
// interfaces of a VM are neither checked nor attached.
func (m *Mock) SetNetworkLookup(n NetworkLookup) {
	m.network = n
}

// resolveNICs returns the network interfaces cfg names, as references and as
// ARM ids. One that does not exist, or is attached to a VM other than vmID, is
// refused before anything is written. The VM keeps no subnet of its
// own: that follows from its interfaces, which can move.
func (m *Mock) resolveNICs(
	ctx context.Context, cfg *driver.InstanceConfig, vmID string,
) (refs []driver.AzureNICRef, ids []string, err error) {
	if len(cfg.NetworkInterfaces) > 0 {
		for _, ref := range cfg.NetworkInterfaces {
			refs = append(refs, ref)
			ids = append(ids, idgen.AzureID(scope.SubscriptionOr(ctx, m.opts.AccountID), ref.ResourceGroup, networkProvider, nicType, ref.Name))
		}
	} else {
		for _, id := range cfg.NetworkInterfaceIDs {
			ref, ok := parseNICID(id)
			if !ok {
				return nil, nil, cerrors.NewReasonf(cerrors.InvalidArgument, netdriver.AzureReasonNICNotFound,
					"malformed networkInterface id %q", id)
			}

			refs = append(refs, ref)
			ids = append(ids, id)
		}
	}

	if m.network == nil {
		return nil, ids, nil
	}

	for _, ref := range refs {
		nic, err := m.network.GetNetworkInterface(ctx, ref.ResourceGroup, ref.Name)
		if err != nil {
			return nil, nil, nicReferenceError(ref, err)
		}

		if nic.VirtualMachineID != "" && nic.VirtualMachineID != vmID {
			return nil, nil, netdriver.AzureNICInUse(netdriver.AzureNICHolder{
				ResourceGroup: ref.ResourceGroup, Name: ref.Name, VMID: nic.VirtualMachineID,
			})
		}
	}

	return refs, ids, nil
}

// attachNIC points one network interface at vmID. The interface can disappear
// after resolveNICs, so a missing one is reported the same way here.
func (m *Mock) attachNIC(ctx context.Context, ref driver.AzureNICRef, vmID string) error {
	if err := m.network.AttachNetworkInterface(ctx, ref.ResourceGroup, ref.Name, vmID); err != nil {
		return nicReferenceError(ref, err)
	}

	return nil
}

// nicReferenceError turns the network service's NotFound into the refusal of
// the VM request that names the interface; any other error stays as it is.
func nicReferenceError(ref driver.AzureNICRef, err error) error {
	if !cerrors.IsNotFound(err) {
		return err
	}

	return cerrors.NewReasonf(cerrors.InvalidArgument, netdriver.AzureReasonNICNotFound,
		"networkProfile references network interface %q which does not exist", ref.Name)
}

// parseNICID reads the resource group and name of a network interface id.
func parseNICID(id string) (driver.AzureNICRef, bool) {
	// /subscriptions/{s}/resourceGroups/{rg}/providers/Microsoft.Network/networkInterfaces/{name}
	const (
		segments, groupAt, typeAt, nameAt = 9, 4, 7, 8
	)

	p := strings.Split(strings.TrimSuffix(id, "/"), "/")
	if len(p) != segments || p[groupAt] == "" || !strings.EqualFold(p[typeAt], nicType) || p[nameAt] == "" {
		return driver.AzureNICRef{}, false
	}

	return driver.AzureNICRef{ResourceGroup: p[groupAt], Name: p[nameAt]}, true
}
