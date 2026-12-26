package compute

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

var _ driver.GCPImageFinder = (*Mock)(nil)

// FindImageGCP returns the image of the given name in the project ctx addresses,
// or the newest one of the family of that name.
func (m *Mock) FindImageGCP(ctx context.Context, project, name string, family bool) (*driver.ImageInfo, error) {
	if family {
		img, ok := m.ImageFromFamilyGCP(ctx, name)
		if !ok {
			return nil, resourceNotFound("projects/" + project + "/global/images/family/" + name)
		}

		return &img, nil
	}

	imgs, err := m.DescribeImages(ctx, nil)
	if err != nil {
		return nil, err
	}

	for i := range imgs {
		if imageNamed(&imgs[i], name) {
			return &imgs[i], nil
		}
	}

	return nil, resourceNotFound("projects/" + project + "/global/images/" + name)
}

// imageNamed reports whether the client knows img as name. An image created
// through the Go API has no name tag.
func imageNamed(img *driver.ImageInfo, name string) bool {
	if tag, ok := img.Tags[driver.GCPImageNameTag]; ok {
		return tag == name
	}

	return img.Name == name
}
