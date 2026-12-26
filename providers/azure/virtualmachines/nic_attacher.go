package virtualmachines

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// NetworkInterfaces is the part of the virtual network service the VM lifecycle
// needs: it looks up the network interfaces a VM's networkProfile names and
// keeps their properties.virtualMachine back-reference in sync with the VM.
type NetworkInterfaces interface {
	// GetNetworkInterface returns the NIC, or a NotFound error.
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

// SetNetworkInterfaces wires the network interfaces in. Without them a VM's
// networkProfile references are accepted unchecked and no NIC points back at
// its VM.
func (m *Mock) SetNetworkInterfaces(n NetworkInterfaces) {
	m.nics = n
}

// checkNICs refuses a reference to a network interface that does not exist or
// is attached to a VM other than vmID, before anything is written.
func (m *Mock) checkNICs(ctx context.Context, refs []driver.AzureNICRef, vmID string) error {
	if m.nics == nil {
		return nil
	}

	for _, ref := range refs {
		nic, err := m.nics.GetNetworkInterface(ctx, ref.ResourceGroup, ref.Name)
		if err != nil {
			return nicReferenceError(ref, err)
		}

		if nic.VirtualMachineID != "" && nic.VirtualMachineID != vmID {
			return netdriver.AzureNICInUse(netdriver.AzureNICHolder{
				ResourceGroup: ref.ResourceGroup, Name: ref.Name, VMID: nic.VirtualMachineID,
			})
		}
	}

	return nil
}

// attachNIC points one network interface at vmID. The interface can disappear
// after checkNICs, so a missing one is reported the same way here.
func (m *Mock) attachNIC(ctx context.Context, ref driver.AzureNICRef, vmID string) error {
	if err := m.nics.AttachNetworkInterface(ctx, ref.ResourceGroup, ref.Name, vmID); err != nil {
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

	return cerrors.NewReasonf(cerrors.InvalidArgument, driver.AzureCodeNetworkInterfaceNotFound,
		"networkProfile references network interface %q which does not exist", ref.Name)
}
