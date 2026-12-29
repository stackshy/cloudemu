package artifactregistry

import (
	"context"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
)

var _ driver.ArtifactRegistryPackages = (*Mock)(nil)

// FindPackageGCP implements driver.ArtifactRegistryPackages.
func (m *Mock) FindPackageGCP(ctx context.Context, repository, pkg string) (*driver.ImageDetail, error) {
	images, err := m.ListImages(ctx, repository)
	if err != nil {
		return nil, err
	}

	for i := range images {
		if images[i].Digest == pkg {
			return &images[i], nil
		}
	}

	return nil, cerrors.New(cerrors.NotFound, "package "+pkg+" not found")
}

// FindVersionGCP implements driver.ArtifactRegistryPackages.
func (m *Mock) FindVersionGCP(ctx context.Context, repository, pkg, version string) (*driver.ImageDetail, error) {
	img, err := m.FindPackageGCP(ctx, repository, pkg)
	if err != nil {
		return nil, err
	}

	if version != img.Digest {
		return nil, cerrors.New(cerrors.NotFound, "version "+version+" not found")
	}

	return img, nil
}

// CheckTagGCP implements driver.ArtifactRegistryPackages.
func (m *Mock) CheckTagGCP(ctx context.Context, repository, pkg, tag string) error {
	img, err := m.FindPackageGCP(ctx, repository, pkg)
	if err != nil {
		return err
	}

	if !slices.Contains(img.Tags, tag) {
		return cerrors.New(cerrors.NotFound, "tag "+tag+" not found")
	}

	return nil
}

// CheckTagVersionGCP implements driver.ArtifactRegistryPackages.
func (m *Mock) CheckTagVersionGCP(ctx context.Context, repository, pkg, ref string) error {
	img, err := m.FindPackageGCP(ctx, repository, pkg)
	if err != nil {
		return err
	}

	if ref == "" {
		return cerrors.New(cerrors.InvalidArgument, "version is required")
	}

	named, version, ok := parseVersionRef(ref)
	if !ok || named != pkg || version != img.Digest {
		return cerrors.New(cerrors.NotFound, "version "+ref+" not found")
	}

	return nil
}

const (
	tagPackagesMarker = "/packages/"
	tagVersionsMarker = "/versions/"
)

// parseVersionRef extracts the package and version ids from a Tag.version
// resource name (".../packages/{pkg}/versions/{version}").
func parseVersionRef(ref string) (pkg, version string, ok bool) {
	pi := strings.Index(ref, tagPackagesMarker)
	vi := strings.Index(ref, tagVersionsMarker)

	if pi < 0 || vi < 0 || vi < pi {
		return "", "", false
	}

	pkg = ref[pi+len(tagPackagesMarker) : vi]
	version = ref[vi+len(tagVersionsMarker):]

	if pkg == "" || version == "" {
		return "", "", false
	}

	return pkg, version, true
}
