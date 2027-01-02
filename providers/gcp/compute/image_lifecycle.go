package compute

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"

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

	return m.setImageTags(imageID, set, remove)
}

// PatchImageGCP changes an image's description, family and labels
// (images.patch).
//
//cloudemu:operation compute
//cloudemu:name SetImageLabelsGCP
func (m *Mock) PatchImageGCP(_ context.Context, imageID string, p *driver.GCPImagePatch) error {
	if err := checkLabels(fieldLabels, p.Labels); err != nil {
		return err
	}

	set := maps.Clone(p.Labels)
	if set == nil {
		set = map[string]string{}
	}

	remove := slices.Clone(p.Remove)

	for tag, value := range map[string]*string{driver.GCPImageDescriptionTag: p.Description, driver.GCPImageFamilyTag: p.Family} {
		switch {
		case value == nil:
		case strings.TrimSpace(*value) == "":
			remove = append(remove, tag)
		default:
			set[tag] = *value
		}
	}

	return m.setImageTags(imageID, set, remove)
}

// setImageTags writes an image's tags, the internal ones included.
func (m *Mock) setImageTags(imageID string, set map[string]string, remove []string) error {
	return setStoreLabels(m.images, imageID, func(v *driver.ImageInfo) *map[string]string { return &v.Tags },
		set, remove, "image")
}
