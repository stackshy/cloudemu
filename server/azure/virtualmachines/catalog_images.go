package virtualmachines

import (
	"net/http"
	"sort"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// imageArtifactType is the only artifact type the catalog serves.
const imageArtifactType = "vmimage"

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
func (h *Handler) serveImageCatalog(w http.ResponseWriter, r *http.Request, subscription, location string, segs []string) {
	if r.Method != http.MethodGet {
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
		return
	}

	images, ok := h.compute.(computedriver.AzurePlatformImages)
	if !ok {
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
		return
	}

	c := imageCtx{images: images, subscription: subscription, location: location}

	// segs: [] | {pub}/artifacttypes/{artifact}/{collection}...
	switch {
	case len(segs) == 0:
		c.writePublishers(w, r)
	case len(segs) < minOfferSegs || !strings.EqualFold(segs[1], "artifacttypes"):
		azurearm.WriteCErr(w, cerrors.New(cerrors.NotFound, "unknown image catalog path "+r.URL.Path))
	case strings.EqualFold(segs[2], imageArtifactType) && strings.EqualFold(segs[3], "offers"):
		c.serveOfferPath(w, r, segs[0], segs[minOfferSegs:])
	case strings.EqualFold(segs[2], extensionArtifactType) && strings.EqualFold(segs[3], "types"):
		h.serveExtensionCatalog(w, r, subscription, location, segs[0], segs[minOfferSegs:])
	default:
		azurearm.WriteCErr(w, cerrors.New(cerrors.NotFound, "unknown image catalog path "+r.URL.Path))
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
	images       computedriver.AzurePlatformImages
	subscription string
	location     string
}

func (c imageCtx) id(parts ...string) string {
	return "/Subscriptions/" + c.subscription + "/Providers/Microsoft.Compute/Locations/" + c.location + "/" + strings.Join(parts, "/")
}

func (c imageCtx) writePublishers(w http.ResponseWriter, r *http.Request) {
	publishers, err := c.images.ListPlatformImagePublishers(r.Context())
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := make([]imageResource, 0, len(publishers))

	for _, p := range publishers {
		out = append(out, imageResource{Name: p, Location: c.location, ID: c.id("Publishers", p)})
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

func (c imageCtx) serveOfferPath(w http.ResponseWriter, r *http.Request, publisher string, rest []string) {
	if len(rest) == 0 {
		c.writeOffers(w, r, publisher)
		return
	}

	if len(rest) > pathSKUs && strings.EqualFold(rest[1], "skus") {
		c.serveSKUPath(w, r, publisher, rest[0], rest[pathSKUStart:])
		return
	}

	spec, err := c.images.GetPlatformImageOffer(r.Context(), publisher, rest[0])

	switch {
	case err != nil:
		azurearm.WriteCErr(w, err)
	case len(rest) == pathOffer:
		writeNoCatalogPath(w, "offer path", rest[0])
	case !strings.EqualFold(rest[1], "skus"):
		writeNoCatalogPath(w, "path", strings.Join(rest, "/"))
	default:
		c.writeSKUs(w, spec)
	}
}

func (c imageCtx) serveSKUPath(w http.ResponseWriter, r *http.Request, publisher, offer string, rest []string) {
	if len(rest) > pathVersions && strings.EqualFold(rest[1], "versions") {
		c.writeVersion(w, r, publisher, offer, rest)
		return
	}

	sku, err := c.images.GetPlatformImageSKU(r.Context(), publisher, offer, rest[0])

	switch {
	case err != nil:
		azurearm.WriteCErr(w, err)
	case len(rest) == pathSKU:
		writeNoCatalogPath(w, "sku path", rest[0])
	case !strings.EqualFold(rest[1], "versions"):
		writeNoCatalogPath(w, "path", strings.Join(rest, "/"))
	default:
		c.writeVersions(w, r, sku)
	}
}

// writeNoCatalogPath answers a URL below a catalog entry that names no
// operation.
func writeNoCatalogPath(w http.ResponseWriter, what, name string) {
	azurearm.WriteCErr(w, cerrors.Newf(cerrors.NotFound, "The platform image %s '%s' was not found.", what, name))
}

func (c imageCtx) writeOffers(w http.ResponseWriter, r *http.Request, publisher string) {
	offers, err := c.images.ListPlatformImageOffers(r.Context(), publisher)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := make([]imageResource, 0, len(offers))

	for i := range offers {
		o := &offers[i]
		out = append(out, imageResource{Name: o.Offer, Location: c.location,
			ID: c.id("Publishers", o.Publisher, "ArtifactTypes", "VMImage", "Offers", o.Offer)})
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

func (c imageCtx) writeSKUs(w http.ResponseWriter, spec *computedriver.AzureImageOffer) {
	out := make([]imageResource, 0, len(spec.SKUs))

	for i := range spec.SKUs {
		s := spec.SKUs[i].Name
		out = append(out, imageResource{Name: s, Location: c.location,
			ID: c.id("Publishers", spec.Publisher, "ArtifactTypes", "VMImage", "Offers", spec.Offer, "Skus", s)})
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

func (c imageCtx) versionID(sku *computedriver.AzureImageSKU, v string) string {
	return c.id("Publishers", sku.Publisher, "ArtifactTypes", "VMImage", "Offers", sku.Offer, "Skus", sku.Name, "Versions", v)
}

// writeVersions lists a sku's versions ascending by name, honoring the OData
// $orderby ("name desc") and $top the CLI and Terraform use to resolve "latest".
func (c imageCtx) writeVersions(w http.ResponseWriter, r *http.Request, sku *computedriver.AzureImageSKU) {
	versions := sku.Versions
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
		out = append(out, imageResource{Name: v, Location: c.location, ID: c.versionID(sku, v)})
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

// writeVersion answers {s}/versions/{v}, the segments path holds.
func (c imageCtx) writeVersion(w http.ResponseWriter, r *http.Request, publisher, offer string, path []string) {
	version := path[pathVersions]

	sku, err := c.images.GetPlatformImageVersion(r.Context(), publisher, offer, path[0], version)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, imageDetail{
		Name: version, Location: c.location, ID: c.versionID(sku, version),
		Properties: imageProperties{
			Architecture: "x64", HyperVGeneration: sku.HyperVGeneration,
			OSDiskImage: osDiskImage{OperatingSystem: sku.OSType}, DataDiskImages: []any{},
		},
	})
}
