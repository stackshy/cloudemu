package driver

import "context"

// ArtifactRegistryPackages is the optional capability to look up the packages of
// a GCP repository. A package is one image, named by its digest, and has one
// version of the same name.
type ArtifactRegistryPackages interface {
	FindPackageGCP(ctx context.Context, repository, pkg string) (*ImageDetail, error)
	FindVersionGCP(ctx context.Context, repository, pkg, version string) (*ImageDetail, error)
	// CheckTagGCP requires the package to have tag.
	CheckTagGCP(ctx context.Context, repository, pkg, tag string) error
	// CheckTagVersionGCP requires ref, the version a tag request names, to be the
	// version of the package.
	CheckTagVersionGCP(ctx context.Context, repository, pkg, ref string) error
}
