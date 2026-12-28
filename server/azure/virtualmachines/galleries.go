package virtualmachines

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

const (
	resourceTypeGalleries   = "galleries"
	subResourceImages       = "images"
	subResourceVersions     = "versions"
	subResourceApplications = "applications"
	galleryMaxDepth         = 5 // {gallery}/images/{image}/versions/{version}
)

type galleryRequest struct {
	Location   string            `json:"location"`
	Tags       map[string]string `json:"tags"`
	Properties struct {
		Description    *string `json:"description"`
		SharingProfile *struct {
			Permissions string `json:"permissions"`
		} `json:"sharingProfile"`
		SoftDeletePolicy *struct {
			IsSoftDeleteEnabled *bool `json:"isSoftDeleteEnabled"`
		} `json:"softDeletePolicy"`
	} `json:"properties"`
}

type galleryIdentifier struct {
	UniqueName string `json:"uniqueName"`
}

type gallerySharing struct {
	Permissions string `json:"permissions"`
}

type gallerySoftDelete struct {
	IsSoftDeleteEnabled bool `json:"isSoftDeleteEnabled"`
}

type galleryRespProps struct {
	Description       string             `json:"description,omitempty"`
	Identifier        galleryIdentifier  `json:"identifier"`
	SharingProfile    *gallerySharing    `json:"sharingProfile,omitempty"`
	SoftDeletePolicy  *gallerySoftDelete `json:"softDeletePolicy,omitempty"`
	ProvisioningState string             `json:"provisioningState"`
}

type galleryResponse struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Type       string            `json:"type"`
	Location   string            `json:"location"`
	Tags       map[string]string `json:"tags,omitempty"`
	Properties galleryRespProps  `json:"properties"`
}

// serveGallery handles Microsoft.Compute/galleries, their image definitions
// and image versions.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) serveGallery(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	store, ok := h.compute.(computedriver.AzureGalleries)
	if !ok {
		writeNotImplemented(w, resourceTypeGalleries)
		return
	}

	switch {
	case rp.ResourceName == "":
		listGalleries(w, r, rp, store)
	case strings.EqualFold(rp.SubResource, subResourceImages):
		if azurearm.TooDeep(w, r, &rp, galleryMaxDepth) {
			return
		}

		if rp.SubResourceAction == "" {
			serveGalleryImage(w, r, rp, store)
			return
		}

		if !strings.EqualFold(rp.SubResourceAction, subResourceVersions) {
			azurearm.RejectChild(w, r, &rp)
			return
		}

		h.serveGalleryImageVersion(w, r, rp, store)
	case !azurearm.GuardLeaf(w, r, &rp, subResourceApplications):
		serveGalleryItem(w, r, rp, store)
	}
}

//nolint:gocritic // rp is a request-scoped value
func listGalleries(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store computedriver.AzureGalleries) {
	if r.Method != http.MethodGet {
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
		return
	}

	all, err := store.ListGalleries(r.Context(), rp.Subscription, rp.ResourceGroup)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	writeValueList(w, all, toGalleryResponse)
}

//nolint:gocritic // rp is a request-scoped value
func serveGalleryItem(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store computedriver.AzureGalleries) {
	ctx := r.Context()

	switch r.Method {
	case http.MethodPut, http.MethodPatch:
		putGallery(w, r, rp, store)
	case http.MethodGet:
		g, err := store.GetGallery(ctx, rp.Subscription, rp.ResourceGroup, rp.ResourceName)
		if err != nil {
			azurearm.WriteCErr(w, err)
			return
		}

		azurearm.WriteJSON(w, http.StatusOK, toGalleryResponse(g))
	case http.MethodDelete:
		writeAsyncDelete(w, r, store.DeleteGallery(ctx, rp.Subscription, rp.ResourceGroup, rp.ResourceName),
			codeCannotDeleteResource)
	default:
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
	}
}

// putGallery serves PUT (create or replace) and PATCH (merge onto the stored
// gallery; tags are replaced when supplied).
//
//nolint:gocritic // rp is a request-scoped value
func putGallery(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store computedriver.AzureGalleries) {
	var req galleryRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	ctx := r.Context()
	cur, getErr := store.GetGallery(ctx, rp.Subscription, rp.ResourceGroup, rp.ResourceName)

	var g computedriver.AzureGallery

	switch {
	case r.Method == http.MethodPatch && getErr != nil:
		azurearm.WriteCErr(w, getErr)
		return
	case r.Method == http.MethodPatch:
		g = *cur
	case req.Location == "":
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonLocationRequired, msgLocationRequired))
		return
	default:
		g = computedriver.AzureGallery{
			Name: rp.ResourceName, Subscription: rp.Subscription, ResourceGroup: rp.ResourceGroup, Location: req.Location,
		}
	}

	req.mergeInto(&g, r.Method == http.MethodPut)

	stored, err := store.PutGallery(ctx, g)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	writeAsyncPut(w, r, putStatus(getErr != nil), toGalleryResponse(stored))
}

// mergeInto copies the fields the request carries onto g. A PUT replaces the
// tags; a PATCH keeps them unless it sends new ones.
func (req *galleryRequest) mergeInto(g *computedriver.AzureGallery, replace bool) {
	if req.Tags != nil || replace {
		g.Tags = req.Tags
	}

	p := &req.Properties
	if p.Description != nil {
		g.Description = *p.Description
	}

	if p.SharingProfile != nil {
		g.SharingPermission = p.SharingProfile.Permissions
	}

	if p.SoftDeletePolicy != nil && p.SoftDeletePolicy.IsSoftDeleteEnabled != nil {
		g.SoftDeleteEnabled = p.SoftDeletePolicy.IsSoftDeleteEnabled
	}
}

func toGalleryResponse(g *computedriver.AzureGallery) galleryResponse {
	props := galleryRespProps{
		Description:       g.Description,
		Identifier:        galleryIdentifier{UniqueName: g.Subscription + "-" + strings.ToUpper(g.Name)},
		ProvisioningState: provisioningSucceeded,
	}

	if g.SharingPermission != "" {
		props.SharingProfile = &gallerySharing{Permissions: g.SharingPermission}
	}

	if g.SoftDeleteEnabled != nil {
		props.SoftDeletePolicy = &gallerySoftDelete{IsSoftDeleteEnabled: *g.SoftDeleteEnabled}
	}

	return galleryResponse{
		ID:   azurearm.BuildResourceID(g.Subscription, g.ResourceGroup, providerName, resourceTypeGalleries, g.Name),
		Name: g.Name, Type: providerName + "/" + resourceTypeGalleries,
		Location: g.Location, Tags: g.Tags, Properties: props,
	}
}
