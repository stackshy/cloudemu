package driver

import cerrors "github.com/stackshy/cloudemu/v2/errors"

// CheckRegion refuses a resource another regional endpoint serves. An empty
// region is the global endpoint, an empty location a resource without a region.
func CheckRegion(kind, name, location, region string) error {
	if region == "" || location == "" || location == region {
		return nil
	}

	return cerrors.Newf(cerrors.NotFound, "%s %q not found", kind, name)
}
