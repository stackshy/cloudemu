package virtualmachines

import (
	"net/http"
	"sort"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// imageSKUSpec is one sku of a marketplace offer with its published versions.
type imageSKUSpec struct {
	name     string
	osType   string
	hyperV   string
	versions []string
}

// imageOfferSpec is one marketplace offer.
type imageOfferSpec struct {
	publisher string
	offer     string
	skus      []imageSKUSpec
}

const (
	osLinux   = "Linux"
	osWindows = "Windows"
	hvGen1    = "V1"
	hvGen2    = "V2"

	// imageArtifactType is the only artifact type the catalog serves.
	imageArtifactType = "vmimage"
)

const (
	pubCanonical = "Canonical"
	pubWindows   = "MicrosoftWindowsServer"
	pubRedHat    = "RedHat"
	pubDebian    = "Debian"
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
var imageCatalog = []imageOfferSpec{
	{pubCanonical, "0001-com-ubuntu-server-jammy", []imageSKUSpec{
		{"22_04-lts", osLinux, hvGen1, verJammy},
		{"22_04-lts-gen2", osLinux, hvGen2, verJammy},
	}},
	{pubCanonical, "0001-com-ubuntu-server-focal", []imageSKUSpec{
		{"20_04-lts", osLinux, hvGen1, verFocal},
		{"20_04-lts-gen2", osLinux, hvGen2, verFocal},
	}},
	{pubCanonical, "ubuntu-24_04-lts", []imageSKUSpec{
		{"server", osLinux, hvGen2, verNoble},
		{"server-gen1", osLinux, hvGen1, verNoble},
	}},
	{pubCanonical, "UbuntuServer", []imageSKUSpec{
		{"18.04-LTS", osLinux, hvGen1, verBionic},
	}},
	{pubWindows, "WindowsServer", []imageSKUSpec{
		{"2016-Datacenter", osWindows, hvGen1, verWin2016},
		{"2019-Datacenter", osWindows, hvGen1, verWin2019},
		{"2022-datacenter", osWindows, hvGen1, verWin2022},
		{"2022-datacenter-g2", osWindows, hvGen2, verWin2022},
		{"2022-datacenter-azure-edition", osWindows, hvGen2, verWin2022},
	}},
	{pubRedHat, "RHEL", []imageSKUSpec{
		{"8-lvm-gen2", osLinux, hvGen2, verRHEL8},
		{"9-lvm-gen2", osLinux, hvGen2, verRHEL9},
		{"9_3", osLinux, hvGen1, verRHEL93},
	}},
	{pubDebian, "debian-11", []imageSKUSpec{
		{"11", osLinux, hvGen1, verDebian11},
		{"11-gen2", osLinux, hvGen2, verDebian11},
	}},
	{pubDebian, "debian-12", []imageSKUSpec{
		{"12", osLinux, hvGen1, verDebian12},
		{"12-gen2", osLinux, hvGen2, verDebian12},
	}},
}

// imageResource mirrors armcompute.VirtualMachineImageResource.
type imageResource struct {
	Name     string `json:"name"`
	Location string `json:"location"`
	ID       string `json:"id,omitempty"`
}

// imageDetail mirrors armcompute.VirtualMachineImage for a pinned version.
type imageDetail struct {
	Name       string          `json:"name"`
	Location   string          `json:"location"`
	ID         string          `json:"id"`
	Properties imageProperties `json:"properties"`
}

type imageProperties struct {
	Architecture     string      `json:"architecture"`
	HyperVGeneration string      `json:"hyperVGeneration"`
	OSDiskImage      osDiskImage `json:"osDiskImage"`
	DataDiskImages   []any       `json:"dataDiskImages"`
}

type osDiskImage struct {
	OperatingSystem string `json:"operatingSystem"`
}

// serveImageCatalog answers GET .../locations/{l}/publishers[...]: the
// publisher, offer, sku and version listings plus a pinned version's detail.
// segs are the path segments that follow "locations/{l}/publishers".
func serveImageCatalog(w http.ResponseWriter, r *http.Request, subscription, location string, segs []string) {
	if r.Method != http.MethodGet {
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
		return
	}

	c := imageCtx{subscription: subscription, location: location}

	// segs: [] | {pub} ... artifacttypes/vmimage/offers[/{o}[/skus[/{s}[/versions[/{v}]]]]]
	switch {
	case len(segs) == 0:
		c.writePublishers(w)
	case len(segs) < minOfferSegs || !strings.EqualFold(segs[1], "artifacttypes") || !strings.EqualFold(segs[2], imageArtifactType) ||
		!strings.EqualFold(segs[3], "offers"):
		azurearm.WriteError(w, http.StatusNotFound, "ResourceNotFound", "unknown image catalog path "+r.URL.Path)
	default:
		c.serveOfferPath(w, r, segs[0], segs[minOfferSegs:])
	}
}

// minOfferSegs is the segment count of {pub}/artifacttypes/vmimage/offers.
const minOfferSegs = 4

// Segment counts of the paths after ".../offers": [{o}, skus, {s}, versions, {v}].
const (
	pathOffer    = 1 // {o}
	pathSKUs     = 2 // {o}/skus
	pathSKUStart = 2 // index of {s}
	pathSKU      = 1 // {s}
	pathVersions = 2 // {s}/versions
)

type imageCtx struct {
	subscription string
	location     string
}

func (c imageCtx) id(parts ...string) string {
	return "/Subscriptions/" + c.subscription + "/Providers/Microsoft.Compute/Locations/" + c.location + "/" + strings.Join(parts, "/")
}

func (c imageCtx) writePublishers(w http.ResponseWriter) {
	seen := map[string]bool{}
	out := []imageResource{}

	for i := range imageCatalog {
		p := imageCatalog[i].publisher
		if seen[p] {
			continue
		}

		seen[p] = true

		out = append(out, imageResource{Name: p, Location: c.location, ID: c.id("Publishers", p)})
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

func (c imageCtx) serveOfferPath(w http.ResponseWriter, r *http.Request, publisher string, rest []string) {
	pub, ok := publisherName(publisher)
	if !ok {
		writeCatalogNotFound(w, "publisher", publisher)
		return
	}

	if len(rest) == 0 {
		c.writeOffers(w, pub)
		return
	}

	spec, ok := findOffer(pub, rest[0])
	if !ok {
		writeCatalogNotFound(w, "offer", rest[0])
		return
	}

	switch {
	case len(rest) == pathOffer:
		writeCatalogNotFound(w, "offer path", rest[0])
	case !strings.EqualFold(rest[1], "skus"):
		writeCatalogNotFound(w, "path", strings.Join(rest, "/"))
	case len(rest) == pathSKUs:
		c.writeSKUs(w, spec)
	default:
		c.serveSKUPath(w, r, spec, rest[pathSKUStart:])
	}
}

func (c imageCtx) serveSKUPath(w http.ResponseWriter, r *http.Request, spec *imageOfferSpec, rest []string) {
	sku, ok := findSKU(spec, rest[0])
	if !ok {
		writeCatalogNotFound(w, "sku", rest[0])
		return
	}

	switch {
	case len(rest) == pathSKU:
		writeCatalogNotFound(w, "sku path", rest[0])
	case !strings.EqualFold(rest[1], "versions"):
		writeCatalogNotFound(w, "path", strings.Join(rest, "/"))
	case len(rest) == pathVersions:
		c.writeVersions(w, r, spec, sku)
	default:
		c.writeVersion(w, spec, sku, rest[2])
	}
}

func (c imageCtx) writeOffers(w http.ResponseWriter, pub string) {
	out := []imageResource{}

	for i := range imageCatalog {
		if imageCatalog[i].publisher == pub {
			o := imageCatalog[i].offer
			out = append(out, imageResource{Name: o, Location: c.location,
				ID: c.id("Publishers", pub, "ArtifactTypes", "VMImage", "Offers", o)})
		}
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

func (c imageCtx) writeSKUs(w http.ResponseWriter, spec *imageOfferSpec) {
	out := make([]imageResource, 0, len(spec.skus))

	for i := range spec.skus {
		s := spec.skus[i].name
		out = append(out, imageResource{Name: s, Location: c.location,
			ID: c.id("Publishers", spec.publisher, "ArtifactTypes", "VMImage", "Offers", spec.offer, "Skus", s)})
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

func (c imageCtx) versionID(spec *imageOfferSpec, sku *imageSKUSpec, v string) string {
	return c.id("Publishers", spec.publisher, "ArtifactTypes", "VMImage", "Offers", spec.offer, "Skus", sku.name, "Versions", v)
}

// writeVersions lists a sku's versions ascending by name, honoring the OData
// $orderby ("name desc") and $top the CLI and Terraform use to resolve "latest".
func (c imageCtx) writeVersions(w http.ResponseWriter, r *http.Request, spec *imageOfferSpec, sku *imageSKUSpec) {
	versions := make([]string, len(sku.versions))
	copy(versions, sku.versions)
	sort.Strings(versions)

	if strings.EqualFold(strings.Join(strings.Fields(r.URL.Query().Get("$orderby")), " "), "name desc") {
		for i, j := 0, len(versions)-1; i < j; i, j = i+1, j-1 {
			versions[i], versions[j] = versions[j], versions[i]
		}
	}

	if top, err := strconv.Atoi(r.URL.Query().Get("$top")); err == nil && top >= 0 && top < len(versions) {
		versions = versions[:top]
	}

	out := make([]imageResource, 0, len(versions))

	for _, v := range versions {
		out = append(out, imageResource{Name: v, Location: c.location, ID: c.versionID(spec, sku, v)})
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

func (c imageCtx) writeVersion(w http.ResponseWriter, spec *imageOfferSpec, sku *imageSKUSpec, version string) {
	for _, v := range sku.versions {
		if v == version {
			azurearm.WriteJSON(w, http.StatusOK, imageDetail{
				Name: v, Location: c.location, ID: c.versionID(spec, sku, v),
				Properties: imageProperties{
					Architecture: "x64", HyperVGeneration: sku.hyperV,
					OSDiskImage: osDiskImage{OperatingSystem: sku.osType}, DataDiskImages: []any{},
				},
			})

			return
		}
	}

	writeCatalogNotFound(w, "version", version)
}

func publisherName(name string) (string, bool) {
	for i := range imageCatalog {
		if strings.EqualFold(imageCatalog[i].publisher, name) {
			return imageCatalog[i].publisher, true
		}
	}

	return "", false
}

func findOffer(publisher, offer string) (*imageOfferSpec, bool) {
	for i := range imageCatalog {
		if imageCatalog[i].publisher == publisher && strings.EqualFold(imageCatalog[i].offer, offer) {
			return &imageCatalog[i], true
		}
	}

	return nil, false
}

func findSKU(spec *imageOfferSpec, name string) (*imageSKUSpec, bool) {
	for i := range spec.skus {
		if strings.EqualFold(spec.skus[i].name, name) {
			return &spec.skus[i], true
		}
	}

	return nil, false
}

// writeCatalogNotFound answers an unknown catalog entry the way real Compute
// does: 404 with a not-found code naming the missing part.
func writeCatalogNotFound(w http.ResponseWriter, what, name string) {
	azurearm.WriteCErr(w, cerrors.Newf(cerrors.NotFound, "The platform image %s '%s' was not found.", what, name))
}
