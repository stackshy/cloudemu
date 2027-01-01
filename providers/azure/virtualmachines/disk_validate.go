package virtualmachines

import (
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

const (
	skuStandardLRS    = "Standard_LRS"
	skuStandardSSDLRS = "StandardSSD_LRS"
	skuStandardSSDZRS = "StandardSSD_ZRS"
	skuPremiumLRS     = "Premium_LRS"
	skuPremiumZRS     = "Premium_ZRS"
	skuPremiumV2LRS   = "PremiumV2_LRS"
	skuUltraSSDLRS    = "UltraSSD_LRS"
)

// validDiskSKUs are the managed-disk sku names Microsoft.Compute/disks accepts.
//
//nolint:gochecknoglobals // static lookup table
var validDiskSKUs = []string{
	skuStandardLRS, skuPremiumLRS, skuStandardSSDLRS, skuUltraSSDLRS,
	skuPremiumZRS, skuStandardSSDZRS, skuPremiumV2LRS,
}

// canonicalDiskSKU returns the canonical-case sku name for name (real ARM
// normalizes "standard_lrs" to "Standard_LRS") and rejects a name Azure does
// not offer. An empty name is allowed and returned as is, so the disk takes
// the default sku.
func canonicalDiskSKU(name string) (string, error) {
	if name == "" {
		return "", nil
	}

	for _, v := range validDiskSKUs {
		if strings.EqualFold(v, name) {
			return v, nil
		}
	}

	return "", cerrors.Newf(cerrors.InvalidArgument,
		"The specified sku name '%s' is not valid. Supported values: %s.", name, strings.Join(validDiskSKUs, ", "))
}

// validCreateOptions are the DiskCreateOption values of the Disks API.
//
//nolint:gochecknoglobals // static lookup table
var validCreateOptions = []string{
	createOptionEmpty, "Attach", "Copy", "CopyFromSanSnapshot", "CopyStart", "FromImage",
	"Import", "ImportSecure", "Restore", "Upload", "UploadPreparedSecure",
}

// canonicalCreateOption returns the canonical-case createOption for option and
// rejects one Azure does not offer. An empty option counts as Empty.
func canonicalCreateOption(option string) (string, error) {
	if option == "" {
		return createOptionEmpty, nil
	}

	for _, v := range validCreateOptions {
		if strings.EqualFold(v, option) {
			return v, nil
		}
	}

	return "", cerrors.Newf(cerrors.InvalidArgument,
		"The value '%s' of parameter 'creationData.createOption' is not valid. Supported values: %s.",
		option, strings.Join(validCreateOptions, ", "))
}

// validateDiskResize rejects shrinking a managed disk: Azure only allows
// growing diskSizeGB. A zero requested size means "unchanged".
func validateDiskResize(current, requested int) error {
	if requested != 0 && requested < current {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Disk size reduction is not supported. Current size is %d GB, requested size is %d GB.", current, requested)
	}

	return nil
}
