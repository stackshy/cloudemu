package virtualmachines

import (
	"maps"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// Image definition property keys the provider models; every other key is
// stored and echoed as sent.
const (
	propOSType            = "osType"
	propOSState           = "osState"
	propHyperVGeneration  = "hyperVGeneration"
	propArchitecture      = "architecture"
	propIdentifier        = "identifier"
	propProvisioningState = "provisioningState"
	propPublisher         = "publisher"
	propOffer             = "offer"
	propSKU               = "sku"
)

type galleryImageRequest struct {
	Location   string            `json:"location"`
	Tags       map[string]string `json:"tags"`
	Properties map[string]any    `json:"properties"`
}

type galleryImageResponse struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Type       string            `json:"type"`
	Location   string            `json:"location"`
	Tags       map[string]string `json:"tags,omitempty"`
	Properties map[string]any    `json:"properties"`
}

// serveGalleryImage handles .../galleries/{g}/images[/{i}].
//
//nolint:gocritic // rp is a request-scoped value
func serveGalleryImage(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store computedriver.AzureGalleries) {
	ctx := r.Context()
	gallery, name := rp.ResourceName, rp.SubResourceName

	switch {
	case name == "" && r.Method == http.MethodGet:
		all, err := store.ListGalleryImages(ctx, rp.Subscription, rp.ResourceGroup, gallery)
		if err != nil {
			azurearm.WriteCErr(w, err)
			return
		}

		writeValueList(w, all, toGalleryImageResponse)
	case name == "":
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
	case r.Method == http.MethodPut || r.Method == http.MethodPatch:
		putGalleryImage(w, r, rp, store)
	case r.Method == http.MethodGet:
		img, err := store.GetGalleryImage(ctx, rp.Subscription, rp.ResourceGroup, gallery, name)
		if err != nil {
			azurearm.WriteCErr(w, err)
			return
		}

		azurearm.WriteJSON(w, http.StatusOK, toGalleryImageResponse(img))
	case r.Method == http.MethodDelete:
		writeAsyncDelete(w, r, store.DeleteGalleryImage(ctx, rp.Subscription, rp.ResourceGroup, gallery, name),
			codeCannotDeleteResource)
	default:
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
	}
}

// putGalleryImage serves PUT (create or replace) and PATCH (merge onto the
// stored definition).
//
//nolint:gocritic // rp is a request-scoped value
func putGalleryImage(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store computedriver.AzureGalleries) {
	var req galleryImageRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	ctx := r.Context()
	gallery, name := rp.ResourceName, rp.SubResourceName
	cur, getErr := store.GetGalleryImage(ctx, rp.Subscription, rp.ResourceGroup, gallery, name)

	var img computedriver.AzureGalleryImage

	switch {
	case r.Method == http.MethodPatch && getErr != nil:
		azurearm.WriteCErr(w, getErr)
		return
	case r.Method == http.MethodPatch:
		img = *cur
		if req.Tags != nil {
			img.Tags = req.Tags
		}
	case req.Location == "":
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonLocationRequired, msgLocationRequired))
		return
	default:
		img = computedriver.AzureGalleryImage{
			Name: name, Subscription: rp.Subscription, ResourceGroup: rp.ResourceGroup, Gallery: gallery,
			Location: req.Location, Tags: req.Tags,
		}
	}

	applyImageProperties(&img, req.Properties)

	stored, err := store.PutGalleryImage(ctx, img)
	if err != nil {
		writePutErr(w, err)
		return
	}

	writeAsyncPut(w, r, putStatus(getErr != nil), toGalleryImageResponse(stored))
}

// applyImageProperties copies the request properties onto img: the modeled
// keys into their fields, every other key into Properties (merged, so a
// PATCH keeps what it does not mention).
func applyImageProperties(img *computedriver.AzureGalleryImage, props map[string]any) {
	rest := maps.Clone(props)
	if rest == nil {
		return
	}

	take := func(key string, dst *string) {
		if v, ok := rest[key].(string); ok {
			*dst = v
		}

		delete(rest, key)
	}

	take(propOSType, &img.OSType)
	take(propOSState, &img.OSState)
	take(propHyperVGeneration, &img.HyperVGeneration)
	take(propArchitecture, &img.Architecture)
	delete(rest, propProvisioningState)

	if id, ok := rest[propIdentifier].(map[string]any); ok {
		pick := func(key string, dst *string) {
			if v, isStr := id[key].(string); isStr {
				*dst = v
			}
		}
		pick(propPublisher, &img.Publisher)
		pick(propOffer, &img.Offer)
		pick(propSKU, &img.SKU)
	}

	delete(rest, propIdentifier)

	if img.Properties == nil {
		img.Properties = map[string]any{}
	}

	maps.Copy(img.Properties, rest)
}

func toGalleryImageResponse(img *computedriver.AzureGalleryImage) galleryImageResponse {
	props := maps.Clone(img.Properties)
	if props == nil {
		props = map[string]any{}
	}

	props[propOSType] = img.OSType
	props[propOSState] = img.OSState
	props[propHyperVGeneration] = img.HyperVGeneration
	props[propArchitecture] = img.Architecture
	props[propIdentifier] = map[string]string{propPublisher: img.Publisher, propOffer: img.Offer, propSKU: img.SKU}
	props[propProvisioningState] = provisioningSucceeded

	return galleryImageResponse{
		ID:   childID(img.Subscription, img.ResourceGroup, resourceTypeGalleries, img.Gallery, subResourceImages, img.Name),
		Name: img.Name, Type: providerName + "/" + resourceTypeGalleries + "/" + subResourceImages,
		Location: img.Location, Tags: img.Tags, Properties: props,
	}
}
