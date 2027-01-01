package compute

import (
	"net/http"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcplist"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// imageFamilySegment is the "family" segment of images/family/{family}, which
// the path parser reads as the image name with the family as the action.
const imageFamilySegment = "family"

const (
	imageKind     = "compute#image"
	imageListKind = "compute#imageList"
)

// getImageFromFamily handles GET .../global/images/family/{family} for the
// project's own images.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) getImageFromFamily(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	lookup, ok := h.compute.(computedriver.GCPImages)
	if !ok {
		writeNotImplemented(w, "images getFromFamily")
		return
	}

	img, err := lookup.ImageFromFamilyGCP(r.Context(), rp.Action)
	if cerrors.IsNotFound(err) {
		writeImageFamilyNotFound(w, rp)
		return
	}

	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	scope := rp
	scope.ResourceName = tagOr(img.Tags, gcpImageNameTag, img.Name)

	gcprest.WriteJSON(w, http.StatusOK, toImageResponse(img, scope, hostFromRequest(r)))
}

// servePublicImages answers the read-only public image projects (debian-cloud,
// ubuntu-os-cloud, ...): get, list and getFromFamily. Writes are refused with
// 403, as they are for any project the caller does not own.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) servePublicImages(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if r.Method != http.MethodGet {
		gcprest.WriteCErr(w, cerrors.New(cerrors.PermissionDenied, "Required 'compute.images.create' permission for 'projects/"+rp.Project+"'"))

		return
	}

	host := hostFromRequest(r)

	switch {
	case rp.ResourceName == "":
		imgs := computedriver.GCPPublicImages(rp.Project)
		out := make([]imageResponse, 0, len(imgs))

		for i := range imgs {
			out = append(out, toPublicImageResponse(&imgs[i], host))
		}

		items, next, ok := gcplist.FilterPage(w, r, out, func(x imageResponse) string { return x.Name })
		if !ok {
			return
		}

		gcprest.WriteJSON(w, http.StatusOK, imageListResponse{
			Kind:          imageListKind,
			ID:            "projects/" + rp.Project + "/global/images",
			Items:         items,
			NextPageToken: next,
			SelfLink:      gcprest.SelfLink(host, rp.Project, gcprest.ScopeGlobal, "", "images", ""),
		})
	case rp.ResourceName == imageFamilySegment && rp.Action != "":
		img, err := h.gce.PublicImageFromFamilyGCP(r.Context(), rp.Project, rp.Action)
		if err != nil {
			gcprest.WriteCErr(w, err)
			return
		}

		gcprest.WriteJSON(w, http.StatusOK, toPublicImageResponse(img, host))
	default:
		img, err := h.gce.GetPublicImageGCP(r.Context(), rp.Project, rp.ResourceName)
		if err != nil {
			gcprest.WriteCErr(w, err)
			return
		}

		gcprest.WriteJSON(w, http.StatusOK, toPublicImageResponse(img, host))
	}
}

//nolint:gocritic // rp is a request-scoped value
func writeImageFamilyNotFound(w http.ResponseWriter, rp gcprest.ResourcePath) {
	gcprest.WriteCErr(w, cerrors.New(cerrors.NotFound,
		"The resource 'projects/"+rp.Project+"/global/images/family/"+rp.Action+"' was not found"))
}

// publicImageArchitecture is the architecture of every public image here.
const publicImageArchitecture = "X86_64"

func toPublicImageResponse(img *computedriver.GCPPublicImage, host string) imageResponse {
	resp := imageResponse{
		Kind:              imageKind,
		ID:                numericID(img.Project + "/" + img.Name),
		Name:              img.Name,
		Status:            diskStatusReady,
		SelfLink:          gcprest.SelfLink(host, img.Project, gcprest.ScopeGlobal, "", "images", img.Name),
		Family:            img.Family,
		DiskSizeGb:        strconv.Itoa(img.DiskSizeGb),
		Description:       img.Description,
		CreationTimestamp: img.CreatedAt,
		SourceType:        imageSourceType,
		Architecture:      publicImageArchitecture,
	}

	if img.Deprecated {
		resp.Deprecated = &computedriver.GCPImageDeprecation{
			State:       "DEPRECATED",
			Replacement: gcprest.SelfLink(host, img.Project, gcprest.ScopeGlobal, "", "images", img.Replacement),
		}
	}

	return resp
}
