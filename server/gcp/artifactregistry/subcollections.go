package artifactregistry

import (
	"net/http"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	crdriver "github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
)

// The driver models docker images by digest without a distinct image-name
// dimension, so each image is surfaced as one AR package (id = digest) with a
// single version (the digest) and its docker tags. This keeps the packages /
// versions / tags / files sub-collections correctly shaped and populated from
// real repository state instead of the previous behavior of silently returning
// the Repository body.

// servePackages dispatches the packages sub-tree: the packages collection, a
// single package, and its versions / tags sub-collections. A single package and
// a single version also accept DELETE (packages.delete / versions.delete); the
// collections, tags, and the packages collection itself remain read-only.
func (h *Handler) servePackages(w http.ResponseWriter, r *http.Request, rt *route) {
	if rt.pkg == "" {
		if !requireGet(w, r, "packages") {
			return
		}

		h.listPackages(w, r, rt)

		return
	}

	switch rt.pkgSub {
	case versionsSeg:
		h.serveVersions(w, r, rt)
	case tagsSeg:
		h.serveTags(w, r, rt)
	case "":
		h.servePackage(w, r, rt)
	default:
		gcprest.WriteCErr(w, cerrors.New(cerrors.NotFound, "unsupported package sub-collection "+rt.pkgSub))
	}
}

// servePackage serves a single package: GET returns it, DELETE removes it (and
// its underlying image), returning a done long-running operation.
func (h *Handler) servePackage(w http.ResponseWriter, r *http.Request, rt *route) {
	switch r.Method {
	case http.MethodGet:
		h.getPackage(w, r, rt)
	case http.MethodDelete:
		h.deletePackage(w, r, rt)
	default:
		gcprest.WriteCErr(w, cerrors.New(cerrors.NotFound, "unsupported package operation"))
	}
}

// serveVersions serves the versions sub-collection: GET lists or gets a version,
// DELETE removes a single version (packages.versions.delete).
func (h *Handler) serveVersions(w http.ResponseWriter, r *http.Request, rt *route) {
	if rt.pkgSubID == "" {
		if !requireGet(w, r, "versions") {
			return
		}

		h.listVersions(w, r, rt)

		return
	}

	switch r.Method {
	case http.MethodGet:
		h.getVersion(w, r, rt)
	case http.MethodDelete:
		h.deleteVersion(w, r, rt)
	default:
		gcprest.WriteCErr(w, cerrors.New(cerrors.NotFound, "unsupported version operation"))
	}
}

// deletePackage removes a package (packages.delete). The driver models one
// image per package keyed by digest, so this deletes that image, and returns a
// done LRO the SDK/gcloud polls.
func (h *Handler) deletePackage(w http.ResponseWriter, r *http.Request, rt *route) {
	if _, ok := h.findImage(w, r, rt); !ok {
		return
	}

	if err := h.registry.DeleteImage(r.Context(), rt.repository, rt.pkg); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteRecorded(w, r, gcprest.EmptyAny(), operationMetadata)
}

// deleteVersion removes a single version (packages.versions.delete). The version
// id must equal the package's digest (one version per image); it deletes the
// backing image and returns a done LRO.
func (h *Handler) deleteVersion(w http.ResponseWriter, r *http.Request, rt *route) {
	img, ok := h.findVersion(w, r, rt)
	if !ok {
		return
	}

	if err := h.registry.DeleteImage(r.Context(), rt.repository, img.Digest); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteRecorded(w, r, gcprest.EmptyAny(), operationMetadata)
}

// requireGet writes a 404 (matching the sub-collection's read-only error shape)
// and returns false when the method is not GET.
func requireGet(w http.ResponseWriter, r *http.Request, what string) bool {
	if r.Method == http.MethodGet {
		return true
	}

	gcprest.WriteCErr(w, cerrors.New(cerrors.NotFound, "unsupported "+what+" operation"))

	return false
}

// getVersion returns a single version (.../packages/{pkg}/versions/{version}).
// The driver models one version per image, keyed by the digest, so the version
// id must equal the package's digest.
func (h *Handler) getVersion(w http.ResponseWriter, r *http.Request, rt *route) {
	img, ok := h.findVersion(w, r, rt)
	if !ok {
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toVersionJSON(rt, img))
}

// getTag returns a single tag (.../packages/{pkg}/tags/{tag}).
func (h *Handler) getTag(w http.ResponseWriter, r *http.Request, rt *route) {
	x, ok := h.packages(w)
	if !ok {
		return
	}

	if err := x.CheckTagGCP(r.Context(), rt.repository, rt.pkg, rt.pkgSubID); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toTagJSON(rt, rt.pkgSubID, rt.pkg))
}

func (h *Handler) repoImages(w http.ResponseWriter, r *http.Request, rt *route) ([]crdriver.ImageDetail, bool) {
	images, err := h.registry.ListImages(r.Context(), rt.repository)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return nil, false
	}

	return images, true
}

func (h *Handler) listPackages(w http.ResponseWriter, r *http.Request, rt *route) {
	out, token, ok := pagedImageList(h, w, r, rt, toPackageJSON)
	if !ok {
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, listPackagesResponse{Packages: out, NextPageToken: token})
}

// pagedImageList lists a repository's images, paginates them, and converts each
// to T. Shared by the packages and files sub-collections; ok is false when it
// has already written an error response.
func pagedImageList[T any](
	h *Handler, w http.ResponseWriter, r *http.Request, rt *route,
	conv func(*route, *crdriver.ImageDetail) T,
) (items []T, nextPageToken string, ok bool) {
	images, ok := h.repoImages(w, r, rt)
	if !ok {
		return nil, "", false
	}

	page, ok := paginateImages(w, r, images)
	if !ok {
		return nil, "", false
	}

	out := make([]T, 0, len(page.Items))
	for i := range page.Items {
		out = append(out, conv(rt, &page.Items[i]))
	}

	return out, page.NextPageToken, true
}

func (h *Handler) getPackage(w http.ResponseWriter, r *http.Request, rt *route) {
	img, ok := h.findImage(w, r, rt)
	if !ok {
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toPackageJSON(rt, img))
}

func (h *Handler) listVersions(w http.ResponseWriter, r *http.Request, rt *route) {
	img, ok := h.findImage(w, r, rt)
	if !ok {
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, listVersionsResponse{Versions: []versionJSON{toVersionJSON(rt, img)}})
}

func (h *Handler) listTags(w http.ResponseWriter, r *http.Request, rt *route) {
	img, ok := h.findImage(w, r, rt)
	if !ok {
		return
	}

	out := make([]tagsJSON, 0, len(img.Tags))
	for _, t := range img.Tags {
		out = append(out, toTagJSON(rt, t, img.Digest))
	}

	gcprest.WriteJSON(w, http.StatusOK, listTagsResponse{Tags: out})
}

func (h *Handler) listFiles(w http.ResponseWriter, r *http.Request, rt *route) {
	out, token, ok := pagedImageList(h, w, r, rt, toFileJSON)
	if !ok {
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, listFilesResponse{Files: out, NextPageToken: token})
}

// packages returns the lookups of packages, writing a 404 when the driver does
// not have them.
func (h *Handler) packages(w http.ResponseWriter) (crdriver.ArtifactRegistryPackages, bool) {
	x, ok := h.registry.(crdriver.ArtifactRegistryPackages)
	if !ok {
		gcprest.WriteCErr(w, cerrors.New(cerrors.NotFound, "packages unsupported"))
	}

	return x, ok
}

// findImage resolves rt.pkg (a digest) to its image, 404ing when absent.
func (h *Handler) findImage(w http.ResponseWriter, r *http.Request, rt *route) (*crdriver.ImageDetail, bool) {
	x, ok := h.packages(w)
	if !ok {
		return nil, false
	}

	img, err := x.FindPackageGCP(r.Context(), rt.repository, rt.pkg)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return nil, false
	}

	return img, true
}

func (h *Handler) findVersion(w http.ResponseWriter, r *http.Request, rt *route) (*crdriver.ImageDetail, bool) {
	x, ok := h.packages(w)
	if !ok {
		return nil, false
	}

	img, err := x.FindVersionGCP(r.Context(), rt.repository, rt.pkg, rt.pkgSubID)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return nil, false
	}

	return img, true
}

func packageResourceName(rt *route, pkg string) string {
	return repositoryResourceName(rt.project, rt.location, rt.repository) + "/packages/" + pkg
}

func toPackageJSON(rt *route, d *crdriver.ImageDetail) packageJSON {
	return packageJSON{
		Name:        packageResourceName(rt, d.Digest),
		DisplayName: d.Digest,
		CreateTime:  d.PushedAt,
		UpdateTime:  d.PushedAt,
	}
}

func toVersionJSON(rt *route, d *crdriver.ImageDetail) versionJSON {
	related := make([]tagsJSON, 0, len(d.Tags))
	for _, t := range d.Tags {
		related = append(related, toTagJSON(rt, t, d.Digest))
	}

	return versionJSON{
		Name:        packageResourceName(rt, d.Digest) + "/versions/" + d.Digest,
		CreateTime:  d.PushedAt,
		UpdateTime:  d.PushedAt,
		RelatedTags: related,
	}
}

func toTagJSON(rt *route, tag, digest string) tagsJSON {
	return tagsJSON{
		Name:    packageResourceName(rt, digest) + "/tags/" + tag,
		Version: packageResourceName(rt, digest) + "/versions/" + digest,
	}
}

func toFileJSON(rt *route, d *crdriver.ImageDetail) fileJSON {
	return fileJSON{
		Name:       repositoryResourceName(rt.project, rt.location, rt.repository) + "/files/" + d.Digest,
		SizeBytes:  strconv.FormatInt(d.SizeBytes, 10),
		Owner:      packageResourceName(rt, d.Digest) + "/versions/" + d.Digest,
		CreateTime: d.PushedAt,
		UpdateTime: d.PushedAt,
	}
}
