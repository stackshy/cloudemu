package compute

import (
	"context"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// unknownImageSizeGb is the disk size of an image whose size is not known.
const unknownImageSizeGb = 10

// imageSizeGb returns the disk size of the image ref names, or 0 when it is
// unknown. A missing image of the caller's own project is refused. A missing
// one of another project is accepted, since the public catalog here has only
// a few of the real images.
func (m *Mock) imageSizeGb(ctx context.Context, ref string) (int, error) {
	if ref == "" {
		return 0, nil
	}

	if img, public := publicImage(ref); public {
		return img.DiskSizeGb, nil
	}

	if !strings.Contains(ref, "global/images/") {
		return 0, nil
	}

	caller := m.project(ctx)
	ctx, project := m.refScope(ctx, ref)
	name, path := lastSegment(ref), "/global/images/"

	find := m.FindImageGCP
	if strings.Contains(ref, "images/family/") {
		find, path = m.ImageFromFamilyGCP, "/global/images/family/"
	}

	img, err := find(ctx, name)

	switch {
	case err == nil:
		return atoiOrZero(img.Tags[driver.GCPImageDiskSizeGbTag]), nil
	case project != caller:
		return 0, nil
	default:
		return 0, notFoundAt("projects/" + project + path + name)
	}
}

// publicImage looks ref up in the public catalog. ok reports whether ref names
// a public image project; an image the catalog lacks is empty.
func publicImage(ref string) (img driver.GCPPublicImage, ok bool) {
	project := scope.FromPath(ref)
	if !driver.IsGCPPublicImageProject(project) {
		return img, false
	}

	if strings.Contains(ref, "images/family/") {
		img, _ = driver.GCPPublicImageFromFamily(project, lastSegment(ref))
	} else {
		img, _ = driver.GetGCPPublicImage(project, lastSegment(ref))
	}

	return img, true
}

// canonicalSourceImage turns the name or family of a public image into its full
// URL, the form Compute Engine keeps. Terraform compares a configured
// "debian-cloud/debian-12" only with that form. Any other reference stays.
func canonicalSourceImage(ref string) string {
	img, _ := publicImage(ref)
	if img.Name == "" {
		return ref
	}

	return "https://www.googleapis.com/compute/v1/projects/" + img.Project + "/global/images/" + img.Name
}

// NewImageGCP checks a new image: it needs a source, and one of the caller's
// project must exist.
func (m *Mock) NewImageGCP(ctx context.Context, i *driver.GCPNewImage) (*driver.ImageConfig, error) {
	if i.Name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "image name required")
	}

	_, found := m.FindImageGCP(ctx, i.Name)
	if err := nameIsFree(found, "image", i.Name); err != nil {
		return nil, err
	}

	if err := driver.ValidateGCPResourceName(i.Name); err != nil {
		return nil, err
	}

	if err := checkLabels(fieldResourceLabels, i.Labels); err != nil {
		return nil, err
	}

	size, err := m.sourceOfNewImage(ctx, i)
	if err != nil {
		return nil, err
	}

	if i.DiskSizeGb > 0 {
		size = i.DiskSizeGb
	}

	tags := withLabels(i.Labels)
	tags[driver.GCPImageNameTag] = i.Name
	putIfSet(tags, driver.GCPImageSourceDiskTag, i.SourceDisk)
	putIfSet(tags, driver.GCPImageSourceSnapshotTag, i.SourceSnapshot)
	putIfSet(tags, driver.GCPImageFamilyTag, i.Family)
	putIfSet(tags, driver.GCPImageDescriptionTag, i.Description)

	if size > 0 || i.SourceSnapshot != "" || i.SourceDisk != "" {
		tags[driver.GCPImageDiskSizeGbTag] = strconv.Itoa(size)
	}

	// An image comes from a disk, snapshot, image or import, never from an
	// instance, so InstanceID stays empty.
	return &driver.ImageConfig{Name: i.Name, Description: sourceDescription(i), Tags: tags}, nil
}

// sourceOfNewImage checks every source of i and returns the size of the one
// the image takes its size from: the snapshot, the image, then the disk.
func (m *Mock) sourceOfNewImage(ctx context.Context, i *driver.GCPNewImage) (int, error) {
	if i.SourceDisk == "" && i.SourceSnapshot == "" && i.SourceImage == "" && !i.RawDisk {
		return 0, cerrors.New(cerrors.InvalidArgument, "Required field 'resource.sourceDisk' not specified")
	}

	diskGb, err := m.diskSizeAt(ctx, i.SourceDisk)
	if err != nil {
		return 0, err
	}

	snapshotGb, err := m.snapshotSizeGb(ctx, i.SourceSnapshot)
	if err != nil {
		return 0, err
	}

	imageGb, err := m.imageSizeGb(ctx, i.SourceImage)
	if err != nil {
		return 0, err
	}

	switch {
	case i.SourceSnapshot != "":
		return snapshotGb, nil
	case imageGb > 0:
		return imageGb, nil
	}

	return diskGb, nil
}

func (m *Mock) diskSizeAt(ctx context.Context, ref string) (int, error) {
	if ref == "" {
		return 0, nil
	}

	ctx, project := m.refScope(ctx, ref)
	name, zone := lastSegment(ref), zoneInPath(ref)

	vol, err := m.FindDiskGCP(ctx, name, zone)
	if err != nil {
		return 0, notFoundAt("projects/" + project + "/zones/" + zone + "/disks/" + name)
	}

	return vol.Size, nil
}

func sourceDescription(i *driver.GCPNewImage) string {
	switch {
	case i.SourceDisk != "":
		return "sourceDisk: " + i.SourceDisk
	case i.SourceSnapshot != "":
		return "sourceSnapshot: " + i.SourceSnapshot
	default:
		return i.Name
	}
}

// FindImageGCP returns the image called name.
func (m *Mock) FindImageGCP(ctx context.Context, name string) (*driver.ImageInfo, error) {
	for _, img := range m.images.All() {
		if (img.Tags[driver.GCPImageNameTag] == name || img.Name == name) && name != "" && m.visible(ctx, img.Tags) {
			return img.Clone(), nil
		}
	}

	return nil, cerrors.Newf(cerrors.NotFound, "image %s not found", name)
}

// sourceImageID returns the id of the image or image family ref names, or ""
// when there is none. A public image's id is its project and name.
func (m *Mock) sourceImageID(ctx context.Context, ref string) string {
	if img, public := publicImage(ref); public {
		if img.Name == "" {
			return ""
		}

		return img.Project + "/" + img.Name
	}

	if !strings.Contains(ref, "global/images/") {
		return ""
	}

	ctx, _ = m.refScope(ctx, ref)

	find := m.FindImageGCP
	if strings.Contains(ref, "images/family/") {
		find = m.ImageFromFamilyGCP
	}

	img, err := find(ctx, lastSegment(ref))
	if err != nil {
		return ""
	}

	return img.ID
}
