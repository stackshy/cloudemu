package compute

import (
	"context"
	"encoding/json"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// ImageDeprecationTag is the internal tag holding an image's deprecation status.
const ImageDeprecationTag = "cloudemu:gcpImageDeprecated"

// Image deprecation states. An empty state or ACTIVE clears the status.
const (
	imageStateActive     = "ACTIVE"
	ImageStateDeprecated = "DEPRECATED"
	imageStateObsolete   = "OBSOLETE"
	imageStateDeleted    = "DELETED"
)

// ImageDeprecation is compute#deprecationStatus.
type ImageDeprecation struct {
	State       string `json:"state,omitempty"`
	Replacement string `json:"replacement,omitempty"`
	Deprecated  string `json:"deprecated,omitempty"`
	Obsolete    string `json:"obsolete,omitempty"`
	Deleted     string `json:"deleted,omitempty"`
}

// ImageDeprecationOf returns the deprecation status recorded in an image's tags.
func ImageDeprecationOf(tags map[string]string) *ImageDeprecation {
	raw := tags[ImageDeprecationTag]
	if raw == "" {
		return nil
	}

	var d ImageDeprecation
	if json.Unmarshal([]byte(raw), &d) != nil {
		return nil
	}

	return &d
}

// DeprecateImageGCP sets or clears an image's deprecation status, as
// images.deprecate does. A deprecated image is no longer returned for its
// family.
//
//cloudemu:operation compute
func (m *Mock) DeprecateImageGCP(ctx context.Context, imageID string, d *ImageDeprecation) error {
	set := map[string]string{}

	var remove []string

	switch d.State {
	case "", imageStateActive:
		remove = append(remove, ImageDeprecationTag)
	case ImageStateDeprecated, imageStateObsolete, imageStateDeleted:
		b, err := json.Marshal(d)
		if err != nil {
			return cerrors.Newf(cerrors.Internal, "encode deprecation status: %v", err)
		}

		set[ImageDeprecationTag] = string(b)
	default:
		return cerrors.Newf(cerrors.InvalidArgument, "Invalid value for field 'resource.state': '%s'.", d.State)
	}

	return m.SetImageLabelsGCP(ctx, imageID, set, remove)
}
