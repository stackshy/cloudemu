package driver

import "context"

// AzureExtensionImage is one virtual machine extension image: a type of a
// publisher with the properties Azure reports for it.
type AzureExtensionImage struct {
	Publisher                  string
	Type                       string
	OSType                     string
	ComputeRole                string
	HandlerSchema              string
	VMScaleSetEnabled          bool
	SupportsMultipleExtensions bool
}

// AzureExtensionImageVersion is one published version of an extension image,
// with the properties of its image.
type AzureExtensionImageVersion struct {
	Version string
	Image   AzureExtensionImage
}

// AzureVMExtensionImages is an OPTIONAL, type-asserted capability implemented
// by the Azure provider only: the catalog of VM extension images
// (artifacttypes/vmextension). Publishers and types match in any case,
// versions exactly. An unknown entry is NotFound and names the missing part.
type AzureVMExtensionImages interface {
	// ListExtensionImageTypes returns the extension types a publisher offers,
	// ordered by type name.
	ListExtensionImageTypes(ctx context.Context, publisher string) ([]AzureExtensionImage, error)
	// ListExtensionImageVersions returns the published versions of one
	// extension type with their properties, oldest first.
	ListExtensionImageVersions(ctx context.Context, publisher, typ string) ([]AzureExtensionImageVersion, error)
	// GetExtensionImageVersion returns the image of one version.
	GetExtensionImageVersion(ctx context.Context, publisher, typ, version string) (*AzureExtensionImage, error)
}
