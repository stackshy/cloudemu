package virtualmachines

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

var _ driver.AzureOperations = (*Mock)(nil)

const computeOpOrigin = "user,system"

// ListOperations returns the Microsoft.Compute provider operations catalog.
func (*Mock) ListOperations(_ context.Context) ([]driver.AzureOperation, error) {
	return append([]driver.AzureOperation(nil), computeOperations...), nil
}

// computeOperations is a representative static catalog of the RBAC operations
// exposed by Microsoft.Compute.
//
//nolint:gochecknoglobals // immutable static catalog
var computeOperations = []driver.AzureOperation{
	computeOp("operations/read", "operations", "Read", "List Microsoft.Compute operations"),
	computeOp("virtualMachines/read", "virtualMachines", "Read", "Get or list virtual machines"),
	computeOp("virtualMachines/write", "virtualMachines", "Write", "Create or update a virtual machine"),
	computeOp("virtualMachines/delete", "virtualMachines", "Delete", "Delete a virtual machine"),
	computeOp("virtualMachines/start/action", "virtualMachines", "Start", "Start a virtual machine"),
	computeOp("virtualMachines/powerOff/action", "virtualMachines", "Power off", "Power off a virtual machine"),
	computeOp("virtualMachines/deallocate/action", "virtualMachines", "Deallocate", "Deallocate a virtual machine"),
	computeOp("virtualMachines/restart/action", "virtualMachines", "Restart", "Restart a virtual machine"),
	computeOp("virtualMachines/redeploy/action", "virtualMachines", "Redeploy", "Redeploy a virtual machine"),
	computeOp("virtualMachines/reimage/action", "virtualMachines", "Reimage", "Reimage a virtual machine"),
	computeOp("virtualMachineScaleSets/read", "virtualMachineScaleSets", "Read", "Get or list virtual machine scale sets"),
	computeOp("virtualMachineScaleSets/write", "virtualMachineScaleSets", "Write", "Create or update a virtual machine scale set"),
	computeOp("virtualMachineScaleSets/delete", "virtualMachineScaleSets", "Delete", "Delete a virtual machine scale set"),
	computeOp("disks/read", "disks", "Read", "Get or list managed disks"),
	computeOp("disks/write", "disks", "Write", "Create or update a managed disk"),
	computeOp("disks/delete", "disks", "Delete", "Delete a managed disk"),
	computeOp("snapshots/read", "snapshots", "Read", "Get or list snapshots"),
	computeOp("snapshots/write", "snapshots", "Write", "Create or update a snapshot"),
	computeOp("snapshots/delete", "snapshots", "Delete", "Delete a snapshot"),
	computeOp("images/read", "images", "Read", "Get or list custom images"),
	computeOp("images/write", "images", "Write", "Create or update a custom image"),
	computeOp("images/delete", "images", "Delete", "Delete a custom image"),
	computeOp("sshPublicKeys/read", "sshPublicKeys", "Read", "Get or list SSH public keys"),
	computeOp("sshPublicKeys/write", "sshPublicKeys", "Write", "Create or update an SSH public key"),
	computeOp("sshPublicKeys/delete", "sshPublicKeys", "Delete", "Delete an SSH public key"),
	computeOp("sshPublicKeys/generateKeyPair/action", "sshPublicKeys", "Generate key pair", "Generate an SSH key pair"),
	computeOp("availabilitySets/read", "availabilitySets", "Read", "Get or list availability sets"),
	computeOp("availabilitySets/write", "availabilitySets", "Write", "Create or update an availability set"),
	computeOp("availabilitySets/delete", "availabilitySets", "Delete", "Delete an availability set"),
	computeOp("galleries/read", "galleries", "Read", "Get or list compute galleries"),
	computeOp("galleries/write", "galleries", "Write", "Create or update a compute gallery"),
	computeOp("galleries/delete", "galleries", "Delete", "Delete a compute gallery"),
	computeOp("skus/read", "skus", "Read", "List resource SKUs"),
}

func computeOp(name, resource, verb, description string) driver.AzureOperation {
	return driver.AzureOperation{
		Name:        providerCompute + "/" + name,
		Origin:      computeOpOrigin,
		Provider:    providerCompute,
		Resource:    resource,
		Operation:   verb,
		Description: description,
	}
}
