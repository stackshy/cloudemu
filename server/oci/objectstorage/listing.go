package objectstorage

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

func (h *Handler) listObjects(w http.ResponseWriter, r *http.Request, bucket string) {
	opts := listOptions(r)
	h.listObjectsWith(w, r, bucket, &opts)
}

func (h *Handler) listObjectsWith(w http.ResponseWriter, r *http.Request, bucket string, opts *driver.ListOptions) {
	objects, prefixes, next, err := h.extras.ListObjectDetails(r.Context(), bucket, *opts)
	if err != nil {
		writeDriverError(w, r, err)
		return
	}

	out := listObjectsBody{Objects: make([]objectSummaryBody, 0, len(objects)), Prefixes: prefixes}

	for i := range objects {
		o := &objects[i]

		digest := o.MD5
		if o.MultipartMD5 != "" {
			digest = o.MultipartMD5
		}

		out.Objects = append(out.Objects, objectSummaryBody{
			Name:         o.Name,
			Size:         o.Size,
			MD5:          digest,
			ETag:         o.ETag,
			TimeCreated:  o.TimeCreated,
			TimeModified: o.TimeModified,
			StorageTier:  o.StorageTier,
		})
	}

	// nextStartWith is an object name, the start of the next page. ListObjects
	// has no opc-next-page header.
	out.NextStartWith = next
	ocirest.WriteJSON(w, r, http.StatusOK, out)
}

// listOptions reads OCI's list parameters. The page starts at the object name
// "start", inclusive, and holds up to "limit" objects and prefixes.
// ListObjects also accepts "startAfter" as an exclusive lower bound.
func listOptions(r *http.Request) driver.ListOptions {
	q := r.URL.Query()

	return driver.ListOptions{
		Prefix:     q.Get("prefix"),
		Delimiter:  q.Get("delimiter"),
		MaxKeys:    listLimit(r),
		PageToken:  q.Get("start"),
		StartAfter: q.Get("startAfter"),
	}
}

// listLimit is the requested page size, or zero when the caller named none.
// Object Storage's own default is 1000, not the 100 shared by the other OCI
// services, so an absent limit is left for the provider to fill in.
func listLimit(r *http.Request) int {
	if r.URL.Query().Get("limit") == "" {
		return 0
	}

	return ocirest.Limit(r)
}

func (h *Handler) listObjectVersions(w http.ResponseWriter, r *http.Request, bucket string) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, r)
		return
	}

	if h.versioned == nil {
		writeDriverError(w, r, errVersioningUnsupported())
		return
	}

	opts := listOptions(r)

	var err error
	if opts.KeyMarker, opts.VersionIDMarker, err = decodeVersionsPage(ocirest.Page(r)); err != nil {
		writeDriverError(w, r, err)
		return
	}

	result, err := h.versioned.ListObjectVersions(r.Context(), bucket, opts)
	if err != nil {
		writeDriverError(w, r, err)
		return
	}

	out := listObjectVersionsBody{
		Items:    make([]objectVersionBody, 0, len(result.Versions)),
		Prefixes: result.CommonPrefixes,
	}

	for i := range result.Versions {
		v := &result.Versions[i]
		out.Items = append(out.Items, objectVersionBody{
			Name:           v.Key,
			Size:           v.Size,
			ETag:           v.ETag,
			TimeModified:   v.LastModified,
			VersionID:      v.VersionID,
			IsDeleteMarker: v.DeleteMarker,
		})
	}

	if result.IsTruncated {
		ocirest.SetNextPage(w, encodeVersionsPage(result.NextKeyMarker, result.NextVersionIDMarker))
	}

	ocirest.WriteJSON(w, r, http.StatusOK, out)
}

// markerSeparator stands between the two markers in a page token. No object
// name holds it.
const markerSeparator = "\x00"

// encodeVersionsPage is the opc-next-page of ListObjectVersions. A page can
// end between two versions of one name, so unlike ListObjects the next page
// has no name to start with and the body has no nextStartWith.
func encodeVersionsPage(key, version string) string {
	return pagination.EncodeKey(key + markerSeparator + version)
}

func decodeVersionsPage(token string) (key, version string, err error) {
	raw, err := pagination.DecodeKey(token)
	if err != nil {
		return "", "", err
	}

	key, version, _ = strings.Cut(raw, markerSeparator)

	return key, version, nil
}
