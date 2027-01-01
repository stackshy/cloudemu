package driver

import "context"

// AzureImageSKU is one sku of a marketplace offer with its published versions,
// oldest first.
type AzureImageSKU struct {
	Publisher        string
	Offer            string
	Name             string
	OSType           string
	HyperVGeneration string
	Versions         []string
}

// AzureImageOffer is one marketplace offer.
type AzureImageOffer struct {
	Publisher string
	Offer     string
	SKUs      []AzureImageSKU
}

// AzurePlatformImages is an OPTIONAL, type-asserted capability implemented by
// the Azure provider only: the marketplace image catalog. Names match in any
// case, versions exactly. An unknown entry is NotFound and names the first part
// that is missing.
type AzurePlatformImages interface {
	ListPlatformImagePublishers(ctx context.Context) ([]string, error)
	ListPlatformImageOffers(ctx context.Context, publisher string) ([]AzureImageOffer, error)
	GetPlatformImageOffer(ctx context.Context, publisher, offer string) (*AzureImageOffer, error)
	GetPlatformImageSKU(ctx context.Context, publisher, offer, sku string) (*AzureImageSKU, error)
	// GetPlatformImageVersion returns the sku with only that version.
	GetPlatformImageVersion(ctx context.Context, publisher, offer, sku, version string) (*AzureImageSKU, error)
}
