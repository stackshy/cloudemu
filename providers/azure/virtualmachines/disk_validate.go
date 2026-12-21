package virtualmachines

import (
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// validDiskSKUs are the managed-disk sku names Microsoft.Compute/disks accepts.
//
//nolint:gochecknoglobals // static lookup table
var validDiskSKUs = []string{
	"Standard_LRS", "Premium_LRS", "StandardSSD_LRS", "UltraSSD_LRS",
	"Premium_ZRS", "StandardSSD_ZRS", "PremiumV2_LRS",
}

// validateDiskSKU rejects a managed-disk sku name Azure does not offer. An
// empty name is allowed (the disk then takes the default sku).
func validateDiskSKU(name string) error {
	if name == "" {
		return nil
	}

	for _, v := range validDiskSKUs {
		if strings.EqualFold(v, name) {
			return nil
		}
	}

	return cerrors.Newf(cerrors.InvalidArgument,
		"The specified sku name '%s' is not valid. Supported values: %s.", name, strings.Join(validDiskSKUs, ", "))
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
