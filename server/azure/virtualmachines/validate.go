package virtualmachines

import (
	"net/http"
	"strings"
)

// errInvalidParameter is the ARM error code real Compute returns for a
// request body that fails schema validation.
const errInvalidParameter = "InvalidParameter"

// missingParam builds the ARM "required property is missing" error real
// Compute returns for an absent mandatory VM property.
func missingParam(target string) *armError {
	return &armError{
		status:  http.StatusBadRequest,
		code:    errInvalidParameter,
		message: "Required parameter '" + target + "' is missing (null).",
	}
}

// validateVMBody checks the properties real Compute requires on a VM PUT:
// hardwareProfile.vmSize, a storageProfile (image reference or an attached OS
// disk), an osProfile when the VM is built from a marketplace image, and a
// network configuration (networkInterfaces or networkInterfaceConfigurations).
// A scale-set Flex member inherits its model from the scale set, so a body that
// names virtualMachineScaleSet is not held to the standalone-VM rules. It
// returns nil when the body is complete.
func validateVMBody(p *vmRequestProps) *armError {
	if p.VirtualMachineScaleSet != nil && p.VirtualMachineScaleSet.ID != "" {
		return nil
	}

	if p.HardwareProfile == nil || p.HardwareProfile.VMSize == "" {
		return missingParam("hardwareProfile.vmSize")
	}

	if ae := validateStorageProfile(p); ae != nil {
		return ae
	}

	if !hasNetworkConfig(p.NetworkProfile) {
		return missingParam("networkProfile.networkInterfaces")
	}

	return nil
}

// validateStorageProfile requires an image reference or an attached OS disk,
// and an osProfile for a marketplace image. An image referenced by id (gallery
// version or managed image) may be specialized, so it needs no osProfile.
func validateStorageProfile(p *vmRequestProps) *armError {
	sp := p.StorageProfile
	if sp == nil {
		return missingParam("storageProfile")
	}

	if sp.OSDisk != nil && strings.EqualFold(sp.OSDisk.CreateOption, createOptionAttach) {
		return nil
	}

	if sp.ImageReference == nil {
		return missingParam("storageProfile.imageReference")
	}

	if sp.ImageReference.ID == "" && p.OSProfile == nil {
		return missingParam("osProfile")
	}

	return nil
}

// hasNetworkConfig reports whether the profile carries at least one NIC
// reference or NIC configuration (the newer networkApiVersion form).
func hasNetworkConfig(n *networkProfile) bool {
	return n != nil && (len(n.NetworkInterfaces) > 0 || len(n.NetworkInterfaceConfigurations) > 0)
}
