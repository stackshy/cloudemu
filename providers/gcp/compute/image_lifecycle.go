package compute

import (
	"context"
	"encoding/json"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// Image deprecation states. An empty state or ACTIVE clears the status.
const (
	imageStateActive     = "ACTIVE"
	imageStateDeprecated = "DEPRECATED"
	imageStateObsolete   = "OBSOLETE"
	imageStateDeleted    = "DELETED"
)

// DeprecateImageGCP sets or clears an image's deprecation status, as
// images.deprecate does. A deprecated image is no longer returned for its
// family.
//
//cloudemu:operation compute
func (m *Mock) DeprecateImageGCP(ctx context.Context, imageID string, d *driver.GCPImageDeprecation) error {
	set := map[string]string{}

	var remove []string

	switch d.State {
	case "", imageStateActive:
		remove = append(remove, driver.GCPImageDeprecationTag)
	case imageStateDeprecated, imageStateObsolete, imageStateDeleted:
		b, err := json.Marshal(d)
		if err != nil {
			return cerrors.Newf(cerrors.Internal, "encode deprecation status: %v", err)
		}

		set[driver.GCPImageDeprecationTag] = string(b)
	default:
		return cerrors.Newf(cerrors.InvalidArgument, "Invalid value for field 'resource.state': '%s'.", d.State)
	}

	return m.SetImageLabelsGCP(ctx, imageID, set, remove)
}
