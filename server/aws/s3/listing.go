package s3

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

const (
	encodingURL  = "url"
	listTypeV2   = "2"
	decimalBase  = 10
	int32BitSize = 32
)

// intParam reads an optional non-negative 32-bit query parameter, answering
// InvalidArgument for anything else as S3 does. set reports its presence.
func intParam(w http.ResponseWriter, q url.Values, name string) (n int, set, ok bool) {
	v := q.Get(name)
	if v == "" {
		return 0, false, true
	}

	parsed, err := strconv.ParseInt(v, decimalBase, int32BitSize)
	if err != nil {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, "Provided "+name+" not an integer or within integer range"))
		return 0, false, false
	}

	if parsed < 0 {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, "Argument "+name+" must be an integer between 0 and 2147483647"))
		return 0, false, false
	}

	return int(parsed), true, true
}

// pageSize reads max-parts or max-uploads: absent means 1000, and larger values
// are capped to it.
func pageSize(w http.ResponseWriter, q url.Values, name string) (int, bool) {
	n, set, ok := intParam(w, q, name)
	if !set {
		return defaultMaxKeys, ok
	}

	return min(n, defaultMaxKeys), ok
}

// keyEncoder applies encoding-type to the key-like fields of a listing.
type keyEncoder string

func encodingFor(w http.ResponseWriter, q url.Values) (keyEncoder, bool) {
	enc := q.Get("encoding-type")
	if enc != "" && enc != encodingURL {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, "Invalid Encoding Method specified in Request"))
		return "", false
	}

	return keyEncoder(enc), true
}

// apply URL-encodes s the way S3 does: form encoding with "/" left as is.
func (e keyEncoder) apply(s string) string {
	if e != encodingURL {
		return s
	}

	return strings.ReplaceAll(url.QueryEscape(s), "%2F", "/")
}

func (e keyEncoder) all(fields ...*string) {
	for _, f := range fields {
		*f = e.apply(*f)
	}
}

func (e keyEncoder) prefixes(prefixes []prefixXML) {
	for i := range prefixes {
		e.all(&prefixes[i].Prefix)
	}
}

func (e keyEncoder) encodeObjects(resp *listBucketResult) {
	resp.EncodingType = string(e)
	e.all(&resp.Prefix, &resp.Delimiter, &resp.NextMarker, &resp.StartAfter)

	if resp.Marker != nil {
		e.all(resp.Marker)
	}

	for i := range resp.Contents {
		e.all(&resp.Contents[i].Key)
	}

	e.prefixes(resp.CommonPrefixes)
}

func (e keyEncoder) encodeVersions(resp *listVersionsResult) {
	resp.EncodingType = string(e)
	e.all(&resp.Prefix, &resp.Delimiter, &resp.KeyMarker, &resp.NextKeyMarker)

	for i := range resp.Versions {
		e.all(&resp.Versions[i].Key)
	}

	for i := range resp.DeleteMarkers {
		e.all(&resp.DeleteMarkers[i].Key)
	}

	e.prefixes(resp.CommonPrefixes)
}

func (e keyEncoder) encodeUploads(resp *listMultipartUploadsResult) {
	resp.EncodingType = string(e)
	e.all(&resp.Prefix, &resp.Delimiter, &resp.KeyMarker, &resp.NextKeyMarker)

	for i := range resp.Uploads {
		e.all(&resp.Uploads[i].Key)
	}

	e.prefixes(resp.CommonPrefixes)
}

// wantsOwner reports whether an <Owner> element belongs on each listed object.
// ListObjects v1 always includes it; only ListObjectsV2 (list-type=2) gates it
// behind fetch-owner=true, omitting it by default.
func wantsOwner(q url.Values) bool {
	return q.Get("list-type") != listTypeV2 || q.Get("fetch-owner") == "true"
}

// listRequest reads the parameters every object listing shares.
func listRequest(w http.ResponseWriter, q url.Values) (opts driver.ListOptions, maxKeys int, enc keyEncoder, ok bool) {
	enc, ok = encodingFor(w, q)
	if !ok {
		return opts, 0, enc, false
	}

	maxKeys, set, ok := intParam(w, q, "max-keys")
	if !ok {
		return opts, 0, enc, false
	}

	opts = driver.ListOptions{
		Prefix:     q.Get("prefix"),
		Delimiter:  q.Get("delimiter"),
		MaxKeys:    maxKeys,
		MaxKeysSet: set,
	}

	// The response echoes the requested max-keys, even above the 1000 cap.
	if !set {
		maxKeys = defaultMaxKeys
	}

	return opts, maxKeys, enc, true
}

// listObjects handles ListObjects (marker) and ListObjectsV2 (continuation-token
// and start-after).
func (h *Handler) listObjects(w http.ResponseWriter, r *http.Request, bucket string) {
	q := r.URL.Query()

	opts, maxKeys, enc, ok := listRequest(w, q)
	if !ok {
		return
	}

	v2 := q.Get("list-type") == listTypeV2
	if v2 {
		opts.PageToken = q.Get("continuation-token")
		opts.StartAfter = q.Get("start-after")
	} else {
		opts.StartAfter = q.Get("marker")
	}

	result, err := h.bucket.ListObjects(r.Context(), bucket, opts)
	if err != nil {
		writeErr(w, err)
		return
	}

	resp := listBucketResult{
		Xmlns:          xmlns,
		Name:           bucket,
		Prefix:         opts.Prefix,
		Delimiter:      opts.Delimiter,
		MaxKeys:        maxKeys,
		IsTruncated:    result.IsTruncated,
		Contents:       listContents(result.Objects, wantsOwner(q), wantsRestoreStatus(r.Header)),
		CommonPrefixes: prefixList(result.CommonPrefixes),
	}

	if v2 {
		// KeyCount counts keys and common prefixes together.
		count := len(result.Objects) + len(result.CommonPrefixes)
		resp.KeyCount = &count
		resp.StartAfter = opts.StartAfter
		resp.ContinuationToken = opts.PageToken
		resp.NextContinuationToken = result.NextPageToken
	} else {
		marker := opts.StartAfter
		resp.Marker = &marker
		resp.NextMarker = nextMarker(opts.Delimiter, result)
	}

	enc.encodeObjects(&resp)
	wire.WriteXML(w, http.StatusOK, resp)
}

// nextMarker is the last key or common prefix of a truncated v1 page. S3 sends
// it only for a delimited listing; otherwise the client uses the last key.
func nextMarker(delimiter string, result *driver.ListResult) string {
	if delimiter == "" || !result.IsTruncated {
		return ""
	}

	return lastListed(result)
}

// lastListed is the greatest key or common prefix on the page.
func lastListed(result *driver.ListResult) string {
	last := ""
	if n := len(result.Objects); n > 0 {
		last = result.Objects[n-1].Key
	}

	if n := len(result.CommonPrefixes); n > 0 {
		last = max(last, result.CommonPrefixes[n-1])
	}

	return last
}

func listContents(objects []driver.ObjectInfo, withOwner, withRestore bool) []objectXML {
	var owner *aclOwnerXML
	if withOwner {
		owner = &aclOwnerXML{ID: cannedOwnerID, DisplayName: cannedOwnerName}
	}

	contents := make([]objectXML, 0, len(objects))

	for i := range objects {
		obj := &objects[i]
		contents = append(contents, objectXML{
			Key:           obj.Key,
			LastModified:  obj.LastModified,
			ETag:          fmt.Sprintf("%q", obj.ETag),
			Size:          int(obj.Size),
			StorageClass:  storageClassOrDefault(obj.StorageClass),
			Owner:         owner,
			RestoreStatus: listRestoreStatus(withRestore, obj.Restore),
		})
	}

	return contents
}

func prefixList(prefixes []string) []prefixXML {
	out := make([]prefixXML, 0, len(prefixes))
	for _, p := range prefixes {
		out = append(out, prefixXML{Prefix: p})
	}

	return out
}

// listObjectVersions handles GET /{bucket}?versions.
func (h *Handler) listObjectVersions(w http.ResponseWriter, r *http.Request, bucket string) {
	q := r.URL.Query()

	opts, maxKeys, enc, ok := listRequest(w, q)
	if !ok {
		return
	}

	opts.KeyMarker = q.Get("key-marker")
	opts.VersionIDMarker = q.Get("version-id-marker")

	result, err := h.collectObjectVersions(r.Context(), bucket, &opts)
	if err != nil {
		writeErr(w, err)
		return
	}

	resp := listVersionsResult{
		Xmlns:               xmlns,
		Name:                bucket,
		Prefix:              opts.Prefix,
		Delimiter:           opts.Delimiter,
		KeyMarker:           opts.KeyMarker,
		VersionIDMarker:     opts.VersionIDMarker,
		MaxKeys:             maxKeys,
		IsTruncated:         result.IsTruncated,
		NextKeyMarker:       result.NextKeyMarker,
		NextVersionIDMarker: result.NextVersionIDMarker,
		CommonPrefixes:      prefixList(result.CommonPrefixes),
	}

	addVersions(&resp, result.Versions)
	enc.encodeVersions(&resp)
	wire.WriteXML(w, http.StatusOK, resp)
}

func addVersions(resp *listVersionsResult, versions []driver.ObjectVersion) {
	for i := range versions {
		v := &versions[i]
		if v.DeleteMarker {
			resp.DeleteMarkers = append(resp.DeleteMarkers, deleteMarkerXML{
				Key: v.Key, VersionID: v.VersionID, IsLatest: v.IsLatest, LastModified: v.LastModified,
			})

			continue
		}

		resp.Versions = append(resp.Versions, objectVersionXML{
			Key: v.Key, VersionID: v.VersionID, IsLatest: v.IsLatest, LastModified: v.LastModified,
			ETag: fmt.Sprintf("%q", v.ETag), Size: v.Size, StorageClass: storageClassOrDefault(v.StorageClass),
		})
	}
}

// collectObjectVersions returns one page of version history. A driver that
// retains no history lists its current objects as the sole "null" version.
func (h *Handler) collectObjectVersions(
	ctx context.Context, bucket string, opts *driver.ListOptions,
) (*driver.VersionListResult, error) {
	if h.versioned != nil {
		return h.versioned.ListObjectVersions(ctx, bucket, *opts)
	}

	opts.StartAfter = opts.KeyMarker

	result, err := h.bucket.ListObjects(ctx, bucket, *opts)
	if err != nil {
		return nil, err
	}

	out := &driver.VersionListResult{CommonPrefixes: result.CommonPrefixes, IsTruncated: result.IsTruncated}
	if result.IsTruncated {
		out.NextKeyMarker = lastListed(result)
	}

	for i := range result.Objects {
		obj := &result.Objects[i]
		out.Versions = append(out.Versions, driver.ObjectVersion{
			Key: obj.Key, VersionID: "null", IsLatest: true,
			Size: obj.Size, ETag: obj.ETag, LastModified: obj.LastModified,
			StorageClass: obj.StorageClass,
		})
	}

	return out, nil
}
