package virtualmachines

import (
	"net/http"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// extensionArtifactType is the artifact type of the VM extension image catalog.
const extensionArtifactType = "vmextension"

// Path tails after ".../publishers/{p}/artifacttypes/vmextension/types".
const (
	extPathType       = 1 // {type}
	extPathVersions   = 2 // {type}/versions
	extPathVersion    = 3 // {type}/versions/{version}
	extVersionsAction = "versions"
)

// extensionImageResource mirrors armcompute.VirtualMachineExtensionImage.
type extensionImageResource struct {
	Name       string                   `json:"name"`
	Location   string                   `json:"location"`
	ID         string                   `json:"id,omitempty"`
	Properties extensionImageProperties `json:"properties"`
}

// extensionImageProperties mirrors
// armcompute.VirtualMachineExtensionImageProperties.
type extensionImageProperties struct {
	OperatingSystem            string `json:"operatingSystem"`
	ComputeRole                string `json:"computeRole"`
	HandlerSchema              string `json:"handlerSchema"`
	VMScaleSetEnabled          bool   `json:"vmScaleSetEnabled"`
	SupportsMultipleExtensions bool   `json:"supportsMultipleExtensions"`
}

// serveExtensionCatalog answers the VM extension image catalog endpoints under
// .../publishers/{publisher}/artifacttypes/vmextension:
//
//	GET .../types                         : extension types
//	GET .../types/{type}/versions         : published versions
//	GET .../types/{type}/versions/{ver}   : one version
//
// The az CLI resolves an extension publisher and type to its newest version
// through the first two when a command omits --version.
func (h *Handler) serveExtensionCatalog(w http.ResponseWriter, r *http.Request, subscription, location, publisher string, rest []string) {
	if r.Method != http.MethodGet {
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
		return
	}

	images, ok := h.compute.(computedriver.AzureVMExtensionImages)
	if !ok {
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
		return
	}

	c := extensionCtx{images: images, subscription: subscription, location: location}

	switch {
	case len(rest) == 0:
		c.writeTypes(w, r, publisher)
	case len(rest) == extPathVersions && strings.EqualFold(rest[1], extVersionsAction):
		c.writeVersions(w, r, publisher, rest[0])
	case len(rest) == extPathVersion && strings.EqualFold(rest[1], extVersionsAction):
		c.writeVersion(w, r, publisher, rest[0], rest[2])
	default:
		azurearm.WriteCErr(w, cerrors.New(cerrors.NotFound, "unknown VM extension image catalog path "+r.URL.Path))
	}
}

type extensionCtx struct {
	images       computedriver.AzureVMExtensionImages
	subscription string
	location     string
}

func (c extensionCtx) id(parts ...string) string {
	return "/Subscriptions/" + c.subscription + "/Providers/Microsoft.Compute/Locations/" + c.location + "/" + strings.Join(parts, "/")
}

func extensionImagePropertiesOf(img *computedriver.AzureExtensionImage) extensionImageProperties {
	return extensionImageProperties{
		OperatingSystem:            img.OSType,
		ComputeRole:                img.ComputeRole,
		HandlerSchema:              img.HandlerSchema,
		VMScaleSetEnabled:          img.VMScaleSetEnabled,
		SupportsMultipleExtensions: img.SupportsMultipleExtensions,
	}
}

func (c extensionCtx) typeID(publisher, typ string) string {
	return c.id("Publishers", publisher, "ArtifactTypes", "VMExtension", "Types", typ)
}

func (c extensionCtx) versionID(publisher, typ, version string) string {
	return c.typeID(publisher, typ) + "/Versions/" + version
}

func (c extensionCtx) writeTypes(w http.ResponseWriter, r *http.Request, publisher string) {
	types, err := c.images.ListExtensionImageTypes(r.Context(), publisher)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := make([]extensionImageResource, 0, len(types))

	for i := range types {
		t := &types[i]
		out = append(out, extensionImageResource{
			Name: t.Type, Location: c.location, ID: c.typeID(t.Publisher, t.Type),
			Properties: extensionImagePropertiesOf(t),
		})
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

// writeVersions lists an extension type's versions oldest first, honoring the
// OData $orderby ("name desc") and $top the CLI uses to resolve "latest".
func (c extensionCtx) writeVersions(w http.ResponseWriter, r *http.Request, publisher, typ string) {
	versions, err := c.images.ListExtensionImageVersions(r.Context(), publisher, typ)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	if strings.EqualFold(strings.Join(strings.Fields(r.URL.Query().Get("$orderby")), " "), "name desc") {
		for i, j := 0, len(versions)-1; i < j; i, j = i+1, j-1 {
			versions[i], versions[j] = versions[j], versions[i]
		}
	}

	if top, err := strconv.Atoi(r.URL.Query().Get("$top")); err == nil && top >= 0 && top < len(versions) {
		versions = versions[:top]
	}

	out := make([]extensionImageResource, 0, len(versions))

	for i := range versions {
		v := &versions[i]
		img := &v.Image

		out = append(out, extensionImageResource{
			Name: v.Version, Location: c.location, ID: c.versionID(img.Publisher, img.Type, v.Version),
			Properties: extensionImagePropertiesOf(img),
		})
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

func (c extensionCtx) writeVersion(w http.ResponseWriter, r *http.Request, publisher, typ, version string) {
	img, err := c.images.GetExtensionImageVersion(r.Context(), publisher, typ, version)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, extensionImageResource{
		Name: version, Location: c.location, ID: c.versionID(img.Publisher, img.Type, version),
		Properties: extensionImagePropertiesOf(img),
	})
}
