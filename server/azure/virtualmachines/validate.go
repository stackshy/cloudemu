package virtualmachines

import computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"

// vmBody is what the request says about the properties the provider requires.
func vmBody(p *vmRequestProps) computedriver.AzureVMBody {
	body := computedriver.AzureVMBody{
		HasSize:          p.HardwareProfile != nil && p.HardwareProfile.VMSize != "",
		HasOSProfile:     p.OSProfile != nil,
		HasNetworkConfig: hasNetworkConfig(p.NetworkProfile),
	}

	if set := p.VirtualMachineScaleSet; set != nil {
		body.ScaleSetID = set.ID
	}

	sp := p.StorageProfile
	if sp == nil {
		return body
	}

	body.HasStorageProfile = true

	if sp.OSDisk != nil {
		body.OSDiskCreateOption = sp.OSDisk.CreateOption
	}

	if sp.ImageReference != nil {
		body.HasImageReference = true
		body.ImageReferenceID = sp.ImageReference.ID
	}

	return body
}

// managedDiskID is the ARM id of the managed disk m names, "" when it names none.
func managedDiskID(m *managedDiskParameters) string {
	if m == nil {
		return ""
	}

	return m.ID
}
