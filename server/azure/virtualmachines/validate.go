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
// disk), an osProfile when the VM is built from an image, and at least one
// network interface. It returns nil when the body is complete.
func validateVMBody(p *vmRequestProps) *armError {
	if p.HardwareProfile == nil || p.HardwareProfile.VMSize == "" {
		return missingParam("hardwareProfile.vmSize")
	}

	sp := p.StorageProfile
	if sp == nil {
		return missingParam("storageProfile")
	}

	attach := sp.OSDisk != nil && strings.EqualFold(sp.OSDisk.CreateOption, createOptionAttach)

	if sp.ImageReference == nil && !attach {
		return missingParam("storageProfile.imageReference")
	}

	if sp.ImageReference != nil && !attach && p.OSProfile == nil {
		return missingParam("osProfile")
	}

	if p.NetworkProfile == nil || len(p.NetworkProfile.NetworkInterfaces) == 0 {
		return missingParam("networkProfile.networkInterfaces")
	}

	return nil
}
