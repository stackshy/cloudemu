package compute

import (
	"context"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// wire handler writes it on images.insert; ImageFromFamilyGCP reads it.
// ImageFromFamilyGCP returns the newest image of the project ctx addresses
// whose family is family, as images.getFromFamily does for a project's own
// images. Ties on the creation timestamp (a fake clock) go to the
// later-created image.
func (m *Mock) ImageFromFamilyGCP(ctx context.Context, family string) (*driver.ImageInfo, error) {
	var best *driver.ImageInfo

	for _, img := range m.images.All() {
		if family == "" || img.Tags[driver.GCPImageFamilyTag] != family ||
			!m.visible(ctx, img.Tags) || driver.GCPImageDeprecationOf(img.Tags) != nil {
			continue
		}

		if best == nil || newerImage(img, best) {
			best = img
		}
	}

	if best == nil {
		return nil, cerrors.Newf(cerrors.NotFound, "image family %q not found", family)
	}

	return best.Clone(), nil
}

// newerImage reports whether a was created after b, falling back to the image
// counter in the ID when the timestamps are equal.
func newerImage(a, b *driver.ImageInfo) bool {
	if a.CreatedAt != b.CreatedAt {
		return a.CreatedAt > b.CreatedAt
	}

	return imageSeq(a.ID) > imageSeq(b.ID)
}

func imageSeq(id string) int {
	i := strings.LastIndex(id, "img-")
	if i < 0 {
		return 0
	}

	n, _ := strconv.Atoi(id[i+len("img-"):])

	return n
}
