package blobstorage

import (
	"fmt"
	"math"
	"net/http"
	"net/url"
	"sort"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/server/wire/azurestorage"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

func (h *Handler) listBlobs(w http.ResponseWriter, r *http.Request, container string, q url.Values) {
	if ext, ok := h.bucket.(storagedriver.AzureVersionedBlob); ok && includesOption(q.Get("include"), "versions") {
		h.listBlobVersions(w, r, ext, container, q)
		return
	}

	maxResults := parseMaxResults(q)

	opts := storagedriver.ListOptions{
		Prefix:    q.Get("prefix"),
		Delimiter: q.Get("delimiter"),
		MaxKeys:   maxResults,
		PageToken: q.Get("marker"),
	}

	result, err := h.bucket.ListObjects(r.Context(), container, opts)
	if err != nil {
		h.writeBlobErr(w, r, container, err)
		return
	}

	out := listBlobsResult{
		ContainerName: bareContainerName(container),
		Prefix:        opts.Prefix,
		Marker:        opts.PageToken,
		Delimiter:     opts.Delimiter,
		NextMarker:    result.NextPageToken,
	}

	includeMetadata := includesOption(q.Get("include"), "metadata")
	out.Blobs.Blobs = appendLiveBlobs(nil, result.Objects, includeMetadata)
	h.fillBlobLeases(r, container, out.Blobs.Blobs)

	for _, p := range result.CommonPrefixes {
		out.Blobs.BlobPrefixes = append(out.Blobs.BlobPrefixes, blobPrefixXML{Name: p})
	}

	if ext, ok := h.bucket.(storagedriver.AzureSoftDeleteBlob); ok && includesOption(q.Get("include"), "deleted") {
		if err := h.appendDeletedBlobs(r, ext, container, opts.Prefix, &out); err != nil {
			h.writeBlobErr(w, r, container, err)
			return
		}
	}

	writeXML(w, out)
}

// appendLiveBlobs renders each listed live blob as a blobXML, attaching metadata
// when the caller asked for include=metadata.
func appendLiveBlobs(dst []blobXML, objects []storagedriver.ObjectInfo, includeMetadata bool) []blobXML {
	for i := range objects {
		obj := &objects[i]

		blobType := obj.BlobType
		if blobType == "" {
			blobType = blobTypeBlockBlob
		}

		bx := blobXML{
			Name: obj.Key,
			Properties: blobPropsXML{
				LastModified:  httpDate(obj.LastModified),
				ETag:          fmt.Sprintf("%q", obj.ETag),
				ContentLength: obj.Size,
				ContentType:   obj.ContentType,
				BlobType:      blobType,
				AccessTier:    obj.AccessTier,
			},
		}

		if includeMetadata && len(obj.Metadata) > 0 {
			bx.Metadata = &metadataXML{Items: obj.Metadata}
		}

		dst = append(dst, bx)
	}

	return dst
}

// appendDeletedBlobs merges the container's soft-deleted blobs into a List Blobs
// include=deleted response, each marked Deleted=true with its DeletedTime and
// RemainingRetentionDays, and re-sorts the combined blob list by name so live
// and soft-deleted blobs interleave as real Azure returns them.
//
// Limitation (deferred): the soft-deleted set is appended on top of the already
// maxresults-bounded live page rather than folded into one merged, uniformly
// paginated live+deleted stream. Real Azure paginates the combined stream and
// carries the deleted tail forward in the continuation marker; here the marker
// tracks only the live listing, so a page can exceed maxresults by the deleted
// count and the deleted tail is not itself continued. This matches real behavior
// for the common small-container case; full merged-stream pagination is future
// work (it needs a marker scheme that encodes both stream positions).
func (*Handler) appendDeletedBlobs(
	r *http.Request, ext storagedriver.AzureSoftDeleteBlob, container, prefix string, out *listBlobsResult,
) error {
	res, err := ext.ListDeletedBlobs(r.Context(), container, storagedriver.ListOptions{Prefix: prefix})
	if err != nil {
		return err
	}

	deletedTrue := true

	for i := range res.Blobs {
		d := &res.Blobs[i]
		remaining := clampRetentionDays(d.RemainingRetentionDays)

		out.Blobs.Blobs = append(out.Blobs.Blobs, blobXML{
			Name: d.Info.Key,
			Properties: blobPropsXML{
				LastModified:           httpDate(d.Info.LastModified),
				ETag:                   fmt.Sprintf("%q", d.Info.ETag),
				ContentLength:          d.Info.Size,
				ContentType:            d.Info.ContentType,
				BlobType:               blobTypeBlockBlob,
				DeletedTime:            httpDate(d.DeletedTime),
				RemainingRetentionDays: &remaining,
			},
			Deleted: &deletedTrue,
		})
	}

	sort.Slice(out.Blobs.Blobs, func(i, j int) bool {
		return out.Blobs.Blobs[i].Name < out.Blobs.Blobs[j].Name
	})

	return nil
}

// clampRetentionDays narrows a non-negative day count to the int32 the wire
// field carries, saturating at the int32 max (a remaining-retention window can
// never approach that, so this only exists to keep the conversion provably
// overflow-free).
func clampRetentionDays(days int) int32 {
	if days < 0 {
		return 0
	}

	if days > math.MaxInt32 {
		return math.MaxInt32
	}

	return int32(days)
}

// listBlobVersions serves GET /{container}?restype=container&comp=list&include=versions,
// rendering every version of the matching blobs with its VersionId and
// IsCurrentVersion marker. Versions sort by blob name then version id, so the
// current version (newest id) appears last within a name, matching Azure.
func (*Handler) listBlobVersions(
	w http.ResponseWriter, r *http.Request, ext storagedriver.AzureVersionedBlob, container string, q url.Values,
) {
	maxResults := parseMaxResults(q)

	res, err := ext.ListBlobVersions(r.Context(), container, storagedriver.ListOptions{
		Prefix: q.Get("prefix"), MaxKeys: maxResults, PageToken: q.Get("marker"),
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	page, err := pagination.KeyedPage(res.Versions,
		func(v storagedriver.ObjectVersion) []string { return []string{v.Key, v.VersionID} },
		pagination.Ascending, q.Get("marker"), maxResults)
	if err != nil {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurestorage.ReasonOutOfRangeInput, "invalid marker"))
		return
	}

	out := listBlobsResult{
		ContainerName: bareContainerName(container),
		Prefix:        q.Get("prefix"),
		Marker:        q.Get("marker"),
		NextMarker:    page.NextPageToken,
	}

	for i := range page.Items {
		v := &page.Items[i]
		isCurrent := v.IsLatest

		out.Blobs.Blobs = append(out.Blobs.Blobs, blobXML{
			Name: v.Key,
			Properties: blobPropsXML{
				LastModified:  httpDate(v.LastModified),
				ETag:          fmt.Sprintf("%q", v.ETag),
				ContentLength: v.Size,
				ContentType:   v.ContentType,
				BlobType:      blobTypeBlockBlob,
			},
			VersionID:        v.VersionID,
			IsCurrentVersion: &isCurrent,
		})
	}

	writeXML(w, out)
}
