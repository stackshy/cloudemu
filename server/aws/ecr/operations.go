package ecr

import (
	"context"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	crdriver "github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
)

const (
	tagStatusTagged   = "TAGGED"
	tagStatusUntagged = "UNTAGGED"
)

func (h *Handler) createRepository(w http.ResponseWriter, r *http.Request) {
	var req createRepositoryRequest
	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	cfg := crdriver.RepositoryConfig{
		Name:               req.RepositoryName,
		Tags:               tagsToMap(req.Tags),
		ImageScanOnPush:    req.ImageScanningConfiguration.ScanOnPush,
		ImageTagMutability: req.ImageTagMutability,
	}
	if req.EncryptionConfiguration != nil {
		cfg.Encryption = &crdriver.EncryptionConfig{
			Type:   req.EncryptionConfiguration.EncryptionType,
			KmsKey: req.EncryptionConfiguration.KmsKey,
		}
	}

	repo, err := h.registry.CreateRepository(r.Context(), cfg)
	if err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteJSON(w, createRepositoryResponse{Repository: toRepositoryJSON(repo)})
}

func (h *Handler) describeRepositories(w http.ResponseWriter, r *http.Request) {
	var req describeRepositoriesRequest
	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	repos, err := h.collectRepositories(r, req.RepositoryNames)
	if err != nil {
		writeErr(w, err)
		return
	}

	page, err := pagination.PaginateSorted(repos,
		func(a, b crdriver.Repository) bool { return a.Name < b.Name },
		req.NextToken, req.MaxResults)
	if err != nil {
		awsjson.WriteError(w, http.StatusBadRequest, "InvalidParameterException", err.Error())
		return
	}

	out := make([]repositoryJSON, 0, len(page.Items))
	for i := range page.Items {
		out = append(out, toRepositoryJSON(&page.Items[i]))
	}

	wire.WriteJSON(w, describeRepositoriesResponse{Repositories: out, NextToken: page.NextPageToken})
}

// collectRepositories returns the named repositories, or all of them when no
// names are given.
func (h *Handler) collectRepositories(r *http.Request, names []string) ([]crdriver.Repository, error) {
	if len(names) == 0 {
		return h.registry.ListRepositories(r.Context())
	}

	repos := make([]crdriver.Repository, 0, len(names))

	for _, name := range names {
		rp, err := h.registry.GetRepository(r.Context(), name)
		if err != nil {
			return nil, err
		}

		repos = append(repos, *rp)
	}

	return repos, nil
}

func (h *Handler) deleteRepository(w http.ResponseWriter, r *http.Request) {
	var req deleteRepositoryRequest
	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	// ECR echoes the deleted repository, so capture it before removal.
	repo, err := h.registry.GetRepository(r.Context(), req.RepositoryName)
	if err != nil {
		writeErr(w, err)
		return
	}

	if err := h.registry.DeleteRepository(r.Context(), req.RepositoryName, req.Force); err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteJSON(w, deleteRepositoryResponse{Repository: toRepositoryJSON(repo)})
}

func (h *Handler) putImage(w http.ResponseWriter, r *http.Request) {
	var req putImageRequest
	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	detail, err := h.registry.PutImage(r.Context(), &crdriver.ImageManifest{
		Repository: req.RepositoryName,
		Tag:        req.ImageTag,
		Digest:     req.ImageDigest,
		MediaType:  req.ImageManifestMediaType,
		SizeBytes:  int64(len(req.ImageManifest)),
		Manifest:   req.ImageManifest,
	})
	if err != nil {
		writePutImageErr(w, err)
		return
	}

	wire.WriteJSON(w, putImageResponse{Image: imageJSON{
		RegistryID:             detail.RegistryID,
		RepositoryName:         detail.Repository,
		ImageID:                imageIDJSON{ImageDigest: detail.Digest, ImageTag: req.ImageTag},
		ImageManifest:          req.ImageManifest,
		ImageManifestMediaType: req.ImageManifestMediaType,
	}})
}

func (h *Handler) listImages(w http.ResponseWriter, r *http.Request) {
	var req repositoryNameRequest
	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	images, err := h.registry.ListImages(r.Context(), req.RepositoryName)
	if err != nil {
		writeErr(w, err)
		return
	}

	images = filterByTagStatus(images, req.Filter.TagStatus)

	ids := make([]imageIDJSON, 0, len(images))
	for i := range images {
		ids = append(ids, imageIDsForDetail(&images[i])...)
	}

	page, err := pagination.PaginateSorted(ids, lessImageID, req.NextToken, req.MaxResults)
	if err != nil {
		awsjson.WriteError(w, http.StatusBadRequest, "InvalidParameterException", err.Error())
		return
	}

	wire.WriteJSON(w, listImagesResponse{ImageIDs: page.Items, NextToken: page.NextPageToken})
}

// lessImageID orders image ids deterministically (digest, then tag) so that
// offset-based pagination tokens stay stable across calls.
func lessImageID(a, b imageIDJSON) bool {
	if a.ImageDigest != b.ImageDigest {
		return a.ImageDigest < b.ImageDigest
	}

	return a.ImageTag < b.ImageTag
}

// imageIDsForDetail expands an image into one id per tag (real ECR lists each
// tag separately), or a digest-only id when untagged.
func imageIDsForDetail(d *crdriver.ImageDetail) []imageIDJSON {
	ids := make([]imageIDJSON, 0, len(d.Tags))

	for _, tag := range d.Tags {
		if tag == "" {
			continue
		}

		ids = append(ids, imageIDJSON{ImageDigest: d.Digest, ImageTag: tag})
	}

	if len(ids) == 0 {
		return []imageIDJSON{{ImageDigest: d.Digest}}
	}

	return ids
}

func (h *Handler) describeImages(w http.ResponseWriter, r *http.Request) {
	var req imageIDsRequest
	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	images, err := h.registry.ListImages(r.Context(), req.RepositoryName)
	if err != nil {
		writeErr(w, err)
		return
	}

	// Real ECR throws ImageNotFoundException when a requested imageId does not
	// resolve to any image in the repository.
	if missing := firstUnmatchedID(images, req.ImageIDs); missing != nil {
		awsjson.WriteError(w, http.StatusBadRequest, "ImageNotFoundException",
			"The image with imageId "+imageReference(*missing)+" does not exist within the repository")
		return
	}

	// The tagStatus filter applies to the repository-wide listing (it is not
	// combined with an explicit imageIds selection in real ECR).
	if len(req.ImageIDs) == 0 {
		images = filterByTagStatus(images, req.Filter.TagStatus)
	}

	details := make([]imageDetailJSON, 0, len(images))

	for i := range images {
		if len(req.ImageIDs) > 0 && !matchesAnyID(&images[i], req.ImageIDs) {
			continue
		}

		details = append(details, h.imageDetailWithScan(r.Context(), req.RepositoryName, &images[i]))
	}

	page, err := pagination.PaginateSorted(details,
		func(a, b imageDetailJSON) bool { return a.ImageDigest < b.ImageDigest },
		req.NextToken, req.MaxResults)
	if err != nil {
		awsjson.WriteError(w, http.StatusBadRequest, "InvalidParameterException", err.Error())
		return
	}

	wire.WriteJSON(w, describeImagesResponse{ImageDetails: page.Items, NextToken: page.NextPageToken})
}

// imageDetailWithScan renders an image and, once it has scan results (scanOnPush
// or an explicit StartImageScan), its imageScanStatus and findings summary; real
// ECR omits both until then.
func (h *Handler) imageDetailWithScan(ctx context.Context, repository string, img *crdriver.ImageDetail) imageDetailJSON {
	detail := toImageDetailJSON(img)

	scan, err := h.registry.GetImageScanResults(ctx, repository, img.Digest)
	if err != nil {
		return detail
	}

	detail.ImageScanStatus = &imageScanStatusJSON{Status: scan.Status}

	if scan.Status == statusComplete {
		detail.ImageScanFindingsSummary = &imageScanFindingsSummaryJSON{
			ImageScanCompletedAt:         epochSeconds(scan.CompletedAt),
			VulnerabilitySourceUpdatedAt: epochSeconds(scan.CompletedAt),
			FindingSeverityCounts:        scan.FindingCounts,
		}
	}

	return detail
}

// firstUnmatchedID returns the first requested image id that matches no image,
// or nil when every requested id resolves (or none were requested).
func firstUnmatchedID(images []crdriver.ImageDetail, ids []imageIDJSON) *imageIDJSON {
	for i := range ids {
		matched := false

		for j := range images {
			if matchesAnyID(&images[j], []imageIDJSON{ids[i]}) {
				matched = true
				break
			}
		}

		if !matched {
			return &ids[i]
		}
	}

	return nil
}

func (h *Handler) batchGetImage(w http.ResponseWriter, r *http.Request) {
	var req imageIDsRequest
	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	images, err := h.registry.ListImages(r.Context(), req.RepositoryName)
	if err != nil {
		writeErr(w, err)
		return
	}

	found := make([]imageJSON, 0, len(req.ImageIDs))
	failures := make([]imageFailureJSON, 0)

	notFound := func(id imageIDJSON) imageFailureJSON {
		return imageFailureJSON{ImageID: id, FailureCode: "ImageNotFound", FailureReason: "Requested image not found"}
	}

	for _, id := range req.ImageIDs {
		detail := findImageDetail(images, id)
		if detail == nil {
			failures = append(failures, notFound(id))
			continue
		}

		// BatchGetImage is the manifest fetch of an image pull, so it goes
		// through GetImage, which records the pull (RepositoryPullCount). An
		// image deleted since the listing is a per-image ImageNotFound failure,
		// exactly like one that never existed; only other errors fail the call.
		if _, gerr := h.registry.GetImage(r.Context(), req.RepositoryName, detail.Digest); gerr != nil {
			if cerrors.IsNotFound(gerr) {
				failures = append(failures, notFound(id))
				continue
			}

			writeErr(w, gerr)

			return
		}

		found = append(found, imageJSON{
			RegistryID:             detail.RegistryID,
			RepositoryName:         detail.Repository,
			ImageID:                imageIDJSON{ImageDigest: detail.Digest, ImageTag: returnedTag(detail, id)},
			ImageManifest:          detail.Manifest,
			ImageManifestMediaType: detail.MediaType,
		})
	}

	wire.WriteJSON(w, batchGetImageResponse{Images: found, Failures: failures})
}

// findImageDetail resolves a requested image id (digest or tag) to a stored
// image detail, or nil when none matches.
func findImageDetail(images []crdriver.ImageDetail, id imageIDJSON) *crdriver.ImageDetail {
	for i := range images {
		if id.ImageDigest != "" && id.ImageDigest == images[i].Digest {
			return &images[i]
		}

		if id.ImageTag != "" && containsTag(images[i].Tags, id.ImageTag) {
			return &images[i]
		}
	}

	return nil
}

// returnedTag picks the tag to echo for a resolved image: the requested tag if
// one was given, otherwise the image's first tag.
func returnedTag(detail *crdriver.ImageDetail, id imageIDJSON) string {
	if id.ImageTag != "" {
		return id.ImageTag
	}

	if len(detail.Tags) > 0 {
		return detail.Tags[0]
	}

	return ""
}

func (h *Handler) batchDeleteImage(w http.ResponseWriter, r *http.Request) {
	var req imageIDsRequest
	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	// A missing repository is a thrown error; missing images become per-image
	// failures, matching real ECR. Snapshotting the images before deletion lets
	// the response echo the digest and every tag a delete removes.
	images, err := h.registry.ListImages(r.Context(), req.RepositoryName)
	if err != nil {
		writeErr(w, err)
		return
	}

	deleted := make([]imageIDJSON, 0, len(req.ImageIDs))
	failures := make([]imageFailureJSON, 0)

	for _, id := range req.ImageIDs {
		detail := findImageDetail(images, id)

		if derr := h.registry.DeleteImage(r.Context(), req.RepositoryName, deleteReference(id)); derr != nil {
			failures = append(failures, imageFailureJSON{
				ImageID:       id,
				FailureCode:   "ImageNotFound",
				FailureReason: "Requested image not found",
			})

			continue
		}

		deleted = append(deleted, deletedImageIDs(detail, id)...)
	}

	wire.WriteJSON(w, batchDeleteImageResponse{ImageIDs: deleted, Failures: failures})
}

// deleteReference chooses the delete target: a tag reference (untag) when a tag
// is given, otherwise the digest (delete the whole manifest). This mirrors ECR,
// where specifying a tag removes just that tag and specifying a digest removes
// the image and all of its tags.
func deleteReference(id imageIDJSON) string {
	if id.ImageTag != "" {
		return id.ImageTag
	}

	return id.ImageDigest
}

// deletedImageIDs builds the imageIds echoed for a successful delete. A tag
// delete echoes the digest plus that tag; a digest delete echoes the digest
// with every tag it removed (or a digest-only id when the image was untagged).
func deletedImageIDs(detail *crdriver.ImageDetail, id imageIDJSON) []imageIDJSON {
	if detail == nil {
		return []imageIDJSON{id}
	}

	if id.ImageTag != "" {
		return []imageIDJSON{{ImageDigest: detail.Digest, ImageTag: id.ImageTag}}
	}

	if len(detail.Tags) == 0 {
		return []imageIDJSON{{ImageDigest: detail.Digest}}
	}

	out := make([]imageIDJSON, 0, len(detail.Tags))
	for _, tag := range detail.Tags {
		out = append(out, imageIDJSON{ImageDigest: detail.Digest, ImageTag: tag})
	}

	return out
}

// filterByTagStatus keeps only images matching an ECR tagStatus filter. An
// empty value or ANY passes every image through.
func filterByTagStatus(images []crdriver.ImageDetail, tagStatus string) []crdriver.ImageDetail {
	want := strings.ToUpper(tagStatus)
	if want != tagStatusTagged && want != tagStatusUntagged {
		return images
	}

	out := make([]crdriver.ImageDetail, 0, len(images))

	for i := range images {
		if (want == tagStatusTagged) == hasAnyTag(&images[i]) {
			out = append(out, images[i])
		}
	}

	return out
}

// hasAnyTag reports whether an image carries at least one non-empty tag.
func hasAnyTag(d *crdriver.ImageDetail) bool {
	for _, t := range d.Tags {
		if t != "" {
			return true
		}
	}

	return false
}

func tagsToMap(tags []tagJSON) map[string]string {
	if len(tags) == 0 {
		return nil
	}

	out := make(map[string]string, len(tags))
	for _, t := range tags {
		out[t.Key] = t.Value
	}

	return out
}

func matchesAnyID(d *crdriver.ImageDetail, ids []imageIDJSON) bool {
	for _, id := range ids {
		if id.ImageDigest != "" && id.ImageDigest == d.Digest {
			return true
		}

		if id.ImageTag != "" && containsTag(d.Tags, id.ImageTag) {
			return true
		}
	}

	return false
}

func containsTag(tags []string, tag string) bool {
	for _, t := range tags {
		if t == tag {
			return true
		}
	}

	return false
}

func (h *Handler) getDownloadURLForLayer(w http.ResponseWriter, r *http.Request) {
	mgr, ok := assertMgr[blobPresigner](h, w, "download URL for layer not supported")
	if !ok {
		return
	}

	var req getDownloadURLForLayerRequest
	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	path, query, err := mgr.PresignLayerDownload(r.Context(), req.RegistryID, req.RepositoryName, req.LayerDigest)
	if err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteJSON(w, getDownloadURLForLayerResponse{
		DownloadURL: presignedURL(r, path, query),
		LayerDigest: req.LayerDigest,
	})
}
