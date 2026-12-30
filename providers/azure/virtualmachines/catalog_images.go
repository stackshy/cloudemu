package virtualmachines

import (
	"context"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

var _ driver.AzurePlatformImages = (*Mock)(nil)

// imageSKU is one sku of an imageOffer with its published versions.
type imageSKU struct {
	name             string
	osType           string
	hyperVGeneration string
	versions         []string
}

// imageOffer is one marketplace offer.
type imageOffer struct {
	publisher string
	offer     string
	skus      []imageSKU
}

const (
	hyperVGen1 = "V1"
	hyperVGen2 = "V2"
)

const (
	publisherCanonical = "Canonical"
	publisherWindows   = "MicrosoftWindowsServer"
	publisherRedHat    = "RedHat"
	publisherDebian    = "Debian"
)

// Published version lists, shared by the gen1/gen2 skus of one offer.
//
//nolint:gochecknoglobals // static lookup table
var (
	verJammy    = []string{"22.04.202310260", "22.04.202312060", "22.04.202403010"}
	verFocal    = []string{"20.04.202310260", "20.04.202401160", "20.04.202403010"}
	verNoble    = []string{"24.04.202404230", "24.04.202406140"}
	verBionic   = []string{"18.04.202204290", "18.04.202401161"}
	verWin2016  = []string{"14393.6614.240104", "14393.6796.240308"}
	verWin2019  = []string{"17763.5329.240104", "17763.5576.240308"}
	verWin2022  = []string{"20348.2227.231109", "20348.2322.240104"}
	verRHEL8    = []string{"8.9.2024020707", "8.10.2024061413"}
	verRHEL9    = []string{"9.3.2024020707", "9.4.2024061413"}
	verRHEL93   = []string{"9.3.2023111617", "9.3.2024012200"}
	verDebian11 = []string{"0.20231004.1523", "0.20240211.1654"}
	verDebian12 = []string{"0.20240325.1700", "0.20240717.1811"}
)

// imageCatalog is the static marketplace image catalog: the common Canonical,
// MicrosoftWindowsServer, RedHat and Debian offers.
//
//nolint:gochecknoglobals // static lookup table
var imageCatalog = []imageOffer{
	{publisherCanonical, "0001-com-ubuntu-server-jammy", []imageSKU{
		{"22_04-lts", osLinux, hyperVGen1, verJammy},
		{"22_04-lts-gen2", osLinux, hyperVGen2, verJammy},
	}},
	{publisherCanonical, "0001-com-ubuntu-server-focal", []imageSKU{
		{"20_04-lts", osLinux, hyperVGen1, verFocal},
		{"20_04-lts-gen2", osLinux, hyperVGen2, verFocal},
	}},
	{publisherCanonical, "ubuntu-24_04-lts", []imageSKU{
		{"server", osLinux, hyperVGen2, verNoble},
		{"server-gen1", osLinux, hyperVGen1, verNoble},
	}},
	{publisherCanonical, "UbuntuServer", []imageSKU{
		{"18.04-LTS", osLinux, hyperVGen1, verBionic},
	}},
	{publisherWindows, "WindowsServer", []imageSKU{
		{"2016-Datacenter", osWindows, hyperVGen1, verWin2016},
		{"2019-Datacenter", osWindows, hyperVGen1, verWin2019},
		{"2022-datacenter", osWindows, hyperVGen1, verWin2022},
		{"2022-datacenter-g2", osWindows, hyperVGen2, verWin2022},
		{"2022-datacenter-azure-edition", osWindows, hyperVGen2, verWin2022},
	}},
	{publisherRedHat, "RHEL", []imageSKU{
		{"8-lvm-gen2", osLinux, hyperVGen2, verRHEL8},
		{"9-lvm-gen2", osLinux, hyperVGen2, verRHEL9},
		{"9_3", osLinux, hyperVGen1, verRHEL93},
	}},
	{publisherDebian, "debian-11", []imageSKU{
		{"11", osLinux, hyperVGen1, verDebian11},
		{"11-gen2", osLinux, hyperVGen2, verDebian11},
	}},
	{publisherDebian, "debian-12", []imageSKU{
		{"12", osLinux, hyperVGen1, verDebian12},
		{"12-gen2", osLinux, hyperVGen2, verDebian12},
	}},
}

// toOffer returns a copy of o, so a caller cannot change the catalog.
func (o *imageOffer) toOffer() driver.AzureImageOffer {
	out := driver.AzureImageOffer{Publisher: o.publisher, Offer: o.offer, SKUs: make([]driver.AzureImageSKU, len(o.skus))}

	for i := range o.skus {
		s := &o.skus[i]
		out.SKUs[i] = driver.AzureImageSKU{
			Publisher: o.publisher, Offer: o.offer,
			Name: s.name, OSType: s.osType, HyperVGeneration: s.hyperVGeneration, Versions: slices.Clone(s.versions),
		}
	}

	return out
}

// imageNotFound is the answer to an unknown catalog entry, naming the missing
// part.
func imageNotFound(what, name string) error {
	return cerrors.Newf(cerrors.NotFound, "The platform image %s '%s' was not found.", what, name)
}

// ListPlatformImagePublishers implements driver.AzurePlatformImages. The
// extension publishers are included too: the az CLI reads this list before it
// asks for the extension types of a publisher.
func (*Mock) ListPlatformImagePublishers(context.Context) ([]string, error) {
	var out []string

	for i := range imageCatalog {
		if p := imageCatalog[i].publisher; !slices.Contains(out, p) {
			out = append(out, p)
		}
	}

	for i := range extensionCatalog {
		if p := extensionCatalog[i].typ.Publisher; !slices.Contains(out, p) {
			out = append(out, p)
		}
	}

	return out, nil
}

// ListPlatformImageOffers implements driver.AzurePlatformImages.
func (*Mock) ListPlatformImageOffers(_ context.Context, publisher string) ([]driver.AzureImageOffer, error) {
	var out []driver.AzureImageOffer

	for i := range imageCatalog {
		if strings.EqualFold(imageCatalog[i].publisher, publisher) {
			out = append(out, imageCatalog[i].toOffer())
		}
	}

	if len(out) == 0 {
		return nil, imageNotFound("publisher", publisher)
	}

	return out, nil
}

// GetPlatformImageOffer implements driver.AzurePlatformImages.
func (m *Mock) GetPlatformImageOffer(ctx context.Context, publisher, offer string) (*driver.AzureImageOffer, error) {
	offers, err := m.ListPlatformImageOffers(ctx, publisher)
	if err != nil {
		return nil, err
	}

	for i := range offers {
		if strings.EqualFold(offers[i].Offer, offer) {
			return &offers[i], nil
		}
	}

	return nil, imageNotFound("offer", offer)
}

// GetPlatformImageSKU implements driver.AzurePlatformImages.
func (m *Mock) GetPlatformImageSKU(ctx context.Context, publisher, offer, sku string) (*driver.AzureImageSKU, error) {
	o, err := m.GetPlatformImageOffer(ctx, publisher, offer)
	if err != nil {
		return nil, err
	}

	for i := range o.SKUs {
		if strings.EqualFold(o.SKUs[i].Name, sku) {
			return &o.SKUs[i], nil
		}
	}

	return nil, imageNotFound("sku", sku)
}

// GetPlatformImageVersion implements driver.AzurePlatformImages.
func (m *Mock) GetPlatformImageVersion(
	ctx context.Context, publisher, offer, sku, version string,
) (*driver.AzureImageSKU, error) {
	s, err := m.GetPlatformImageSKU(ctx, publisher, offer, sku)
	if err != nil {
		return nil, err
	}

	if !slices.Contains(s.Versions, version) {
		return nil, imageNotFound("version", version)
	}

	s.Versions = []string{version}

	return s, nil
}
