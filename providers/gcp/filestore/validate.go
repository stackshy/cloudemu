package filestore

import (
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/filestore/driver"
)

// checkShares checks the enums of the NFS export options. An empty one takes
// its default.
// https://cloud.google.com/filestore/docs/reference/rest/v1/projects.locations.instances
func checkShares(shares []driver.FileShare) error {
	for i := range shares {
		for _, o := range shares[i].NFSExportOptions {
			if err := checkEnum("accessMode", o.AccessMode, "READ_ONLY", "READ_WRITE"); err != nil {
				return err
			}

			if err := checkEnum("squashMode", o.SquashMode, "NO_ROOT_SQUASH", "ROOT_SQUASH"); err != nil {
				return err
			}
		}
	}

	return nil
}

func checkNetworks(networks []driver.Network) error {
	for i := range networks {
		for _, mode := range networks[i].Modes {
			if !slices.Contains([]string{"ADDRESS_MODE_UNSPECIFIED", "MODE_IPV4", "MODE_IPV6"}, mode) {
				return cerrors.New(cerrors.InvalidArgument, "invalid network mode")
			}
		}

		if err := checkEnum("connectMode", networks[i].ConnectMode,
			"DIRECT_PEERING", "PRIVATE_SERVICE_ACCESS", "PRIVATE_SERVICE_CONNECT"); err != nil {
			return err
		}
	}

	return nil
}

func checkEnum(field, value string, allowed ...string) error {
	if value == "" || slices.Contains(allowed, value) {
		return nil
	}

	return cerrors.New(cerrors.InvalidArgument, "invalid "+field)
}
