package ecr

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
)

// The account setting that turns cross-repository blob mounting on.
const (
	settingBlobMounting = "BLOB_MOUNTING"
	settingEnabled      = "ENABLED"
)

// uploadPath is the Location of an upload session.
func uploadPath(repo, id string) string { return v2Prefix + repo + uploadsMarker + id }

// blobPath is the Location of a stored blob.
func blobPath(repo, digest string) string { return v2Prefix + repo + blobsMarker + digest }

// serveBlob dispatches /v2/<name>/blobs/<digest>. ECR does not let registry
// clients delete layers, so DELETE is UNSUPPORTED.
func (d *DataPlane) serveBlob(w http.ResponseWriter, r *http.Request, rt route) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeUnsupported(w)
		return
	}

	if !digestPattern.MatchString(rt.ref) {
		writeOCIError(w, http.StatusBadRequest, codeDigestInvalid, "invalid digest "+strconv.Quote(rt.ref), nil)
		return
	}

	h := w.Header()

	// HEAD (the layer-exists probe of every push) needs only the size.
	if r.Method == http.MethodHead {
		size, err := d.reg.StatBlob(r.Context(), rt.name, rt.ref)
		if err != nil {
			writeBackendErr(w, err)
			return
		}

		setBlobHeaders(h, rt.ref)
		h.Set(headerContentLength, strconv.FormatInt(size, 10))
		w.WriteHeader(http.StatusOK)

		return
	}

	if d.blobRedirect {
		path, query, perr := d.reg.PresignBlobDownload(r.Context(), "", rt.name, rt.ref)
		if perr != nil {
			writeBackendErr(w, perr)
			return
		}

		h.Set(headerContentDigest, rt.ref)
		h.Set(headerLocation, presignedURL(r, path, query))
		h.Set(headerContentLength, "0")
		w.WriteHeader(http.StatusTemporaryRedirect)

		return
	}

	data, err := d.reg.GetBlob(r.Context(), rt.name, rt.ref)
	if err != nil {
		writeBackendErr(w, err)
		return
	}

	// ServeContent honors Range, which clients use to resume an interrupted
	// layer download.
	setBlobHeaders(h, rt.ref)
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}

// servePresignedBlob serves GET/HEAD against a presigned starport S3-style
// layer URL (/prod-<region>-starport-layer-bucket/...). Signature and expiry
// are verified by the provider before returning the blob bytes.
func (d *DataPlane) servePresignedBlob(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeS3Error(w, http.StatusMethodNotAllowed, "MethodNotAllowed",
			"The specified method is not allowed against this resource.")

		return
	}

	region, accountID, repo, digest, ok := parseStarportBlobPath(r.URL.Path)
	if !ok {
		writeS3Error(w, http.StatusForbidden, "AccessDenied", "Access Denied")
		return
	}

	data, err := d.reg.GetSignedBlob(r.Context(), region, accountID, repo, digest, r.URL.Query())
	if err != nil {
		writePresignedErr(w, err)
		return
	}

	setBlobHeaders(w.Header(), digest)
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}

func writePresignedErr(w http.ResponseWriter, err error) {
	switch {
	case cerrors.IsPermissionDenied(err):
		writeS3Error(w, http.StatusForbidden, "AccessDenied", cerrors.Message(err))
	case cerrors.IsNotFound(err):
		writeS3Error(w, http.StatusNotFound, "NoSuchKey", cerrors.Message(err))
	default:
		writeS3Error(w, http.StatusInternalServerError, "InternalError", cerrors.Message(err))
	}
}

type s3ErrorXML struct {
	XMLName xml.Name `xml:"Error"`
	Code    string   `xml:"Code"`
	Message string   `xml:"Message"`
}

func writeS3Error(w http.ResponseWriter, status int, code, msg string) {
	wire.WriteXML(w, status, s3ErrorXML{Code: code, Message: msg})
}

func parseStarportBlobPath(path string) (region, accountID, repo, digest string, ok bool) {
	trimmed, hasPrefix := strings.CutPrefix(path, "/")
	if !hasPrefix {
		return "", "", "", "", false
	}

	bucket, rest, hasRest := strings.Cut(trimmed, "/")
	if !hasRest {
		return "", "", "", "", false
	}

	m := starportBucketPattern.FindStringSubmatch(bucket)
	if m == nil {
		return "", "", "", "", false
	}

	accountID, tail, hasTail := strings.Cut(rest, "/")
	if !hasTail || accountID == "" {
		return "", "", "", "", false
	}

	i := strings.LastIndex(tail, blobsMarker)
	if i <= 0 {
		return "", "", "", "", false
	}

	repo = tail[:i]
	digest = tail[i+len(blobsMarker):]

	if !repoNamePattern.MatchString(repo) || !digestPattern.MatchString(digest) {
		return "", "", "", "", false
	}

	return m[1], accountID, repo, digest, true
}

func presignedURL(r *http.Request, path string, query url.Values) string {
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}

	u := url.URL{
		Scheme:   scheme,
		Host:     r.Host,
		Path:     path,
		RawQuery: query.Encode(),
	}

	return u.String()
}

// setBlobHeaders sets the headers every blob response carries.
func setBlobHeaders(h http.Header, digest string) {
	h.Set(headerContentType, contentTypeOctet)
	h.Set(headerContentDigest, digest)
	h.Set(headerETag, `"`+digest+`"`)
}

// serveUpload dispatches /v2/<name>/blobs/uploads/[<id>].
func (d *DataPlane) serveUpload(w http.ResponseWriter, r *http.Request, rt route) {
	if rt.ref == "" {
		if r.Method != http.MethodPost {
			writeUnsupported(w)
			return
		}

		d.startUpload(w, r, rt.name)

		return
	}

	switch r.Method {
	case http.MethodPatch:
		d.patchUpload(w, r, rt)
	case http.MethodPut:
		d.completeUpload(w, r, rt)
	case http.MethodGet:
		d.uploadStatus(w, r, rt)
	case http.MethodDelete:
		d.cancelUpload(w, r, rt)
	default:
		writeUnsupported(w)
	}
}

// startUpload serves POST .../blobs/uploads/: a cross-repository mount
// (?mount=&from=), a monolithic upload (?digest= with the whole blob as the
// body), or the start of a resumable upload.
func (d *DataPlane) startUpload(w http.ResponseWriter, r *http.Request, repo string) {
	if !d.createOnPush(w, r, repo) {
		return
	}

	q := r.URL.Query()

	if mount, from := q.Get("mount"), q.Get("from"); mount != "" && from != "" {
		if d.tryMount(w, r, repo, from, mount) {
			return
		}
	}

	if digest := q.Get("digest"); digest != "" {
		d.monolithicUpload(w, r, repo, digest)
		return
	}

	id, err := d.reg.StartLayerUpload(r.Context(), repo)
	if err != nil {
		writeBackendErr(w, err)
		return
	}

	writeUploadProgress(w, repo, id, 0, http.StatusAccepted)
}

// tryMount links a blob another repository holds. It reports false, leaving
// the response unwritten, when the source does not hold the blob or the
// registry has not turned blob mounting on: the distribution spec then has the
// registry open a normal upload instead. Real ECR mounts only when the
// BLOB_MOUNTING account setting is ENABLED (PutAccountSetting), and ignores the
// mount parameters otherwise.
func (d *DataPlane) tryMount(w http.ResponseWriter, r *http.Request, repo, from, digest string) bool {
	if !digestPattern.MatchString(digest) || !repoNamePattern.MatchString(from) {
		return false
	}

	if _, value, err := d.reg.GetAccountSetting(r.Context(), settingBlobMounting); err != nil || value != settingEnabled {
		return false
	}

	if _, err := d.reg.MountBlob(r.Context(), repo, from, digest); err != nil {
		if isException(err, excLayersNotFound) {
			return false
		}

		writeBackendErr(w, err)

		return true
	}

	writeBlobCreated(w, repo, digest)

	return true
}

func (d *DataPlane) monolithicUpload(w http.ResponseWriter, r *http.Request, repo, digest string) {
	data, ok := readBody(w, r)
	if !ok {
		return
	}

	if _, err := d.reg.PutBlob(r.Context(), repo, digest, data); err != nil {
		writeBackendErr(w, err)
		return
	}

	writeBlobCreated(w, repo, digest)
}

// patchUpload serves PATCH, one chunk of a resumable upload. A Content-Range
// must start where the previous chunk ended and cover exactly the body.
func (d *DataPlane) patchUpload(w http.ResponseWriter, r *http.Request, rt route) {
	data, ok := readBody(w, r)
	if !ok {
		return
	}

	start, ok := chunkStart(r.Header.Get(headerContentRange), len(data))
	if !ok {
		writeOCIError(w, http.StatusRequestedRangeNotSatisfiable, codeBlobUploadInvalid,
			"invalid Content-Range "+strconv.Quote(r.Header.Get(headerContentRange)), nil)

		return
	}

	offset, err := d.reg.UploadLayerPart(r.Context(), rt.name, rt.ref, start, data)
	if err != nil {
		if isException(err, excInvalidLayerPart) {
			w.Header().Set(headerRange, rangeValue(offset))
		}

		writeBackendErr(w, err)

		return
	}

	writeUploadProgress(w, rt.name, rt.ref, offset, http.StatusAccepted)
}

// completeUpload serves PUT ?digest=, which may carry a last chunk.
func (d *DataPlane) completeUpload(w http.ResponseWriter, r *http.Request, rt route) {
	digest := r.URL.Query().Get("digest")
	if !digestPattern.MatchString(digest) {
		writeOCIError(w, http.StatusBadRequest, codeDigestInvalid, "missing or invalid digest "+strconv.Quote(digest), nil)
		return
	}

	data, ok := readBody(w, r)
	if !ok {
		return
	}

	if _, err := d.reg.CompleteLayerUpload(r.Context(), rt.name, rt.ref, digest, data); err != nil {
		writeBackendErr(w, err)
		return
	}

	writeBlobCreated(w, rt.name, digest)
}

func (d *DataPlane) uploadStatus(w http.ResponseWriter, r *http.Request, rt route) {
	offset, err := d.reg.LayerUploadStatus(r.Context(), rt.name, rt.ref)
	if err != nil {
		writeBackendErr(w, err)
		return
	}

	writeUploadProgress(w, rt.name, rt.ref, offset, http.StatusNoContent)
}

func (d *DataPlane) cancelUpload(w http.ResponseWriter, r *http.Request, rt route) {
	if err := d.reg.CancelLayerUpload(r.Context(), rt.name, rt.ref); err != nil {
		writeBackendErr(w, err)
		return
	}

	w.Header().Set(headerContentLength, "0")
	w.WriteHeader(http.StatusNoContent)
}

// readBody reads a request body, writing BLOB_UPLOAD_INVALID when it cannot.
func readBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	data, err := io.ReadAll(r.Body)
	if err != nil {
		writeOCIError(w, http.StatusBadRequest, codeBlobUploadInvalid, "reading upload body: "+err.Error(), nil)
		return nil, false
	}

	return data, true
}

// chunkStart parses a PATCH Content-Range ("<start>-<end>", inclusive). An
// absent header means "append" (noRangeStart). The range must cover exactly
// n bytes.
func chunkStart(contentRange string, n int) (int64, bool) {
	if contentRange == "" {
		return noRangeStart, true
	}

	lo, hi, ok := strings.Cut(strings.TrimPrefix(contentRange, "bytes="), "-")
	if !ok {
		return 0, false
	}

	start, err1 := strconv.ParseInt(lo, 10, 64)
	end, err2 := strconv.ParseInt(hi, 10, 64)

	if err1 != nil || err2 != nil || start < 0 || end < start || end-start+1 != int64(n) {
		return 0, false
	}

	return start, true
}

// noRangeStart mirrors the provider's "append at the current offset" start.
const noRangeStart = -1

// rangeValue renders the received-bytes Range header: "0-<last byte>", and
// "0-0" before any byte arrives, as the reference registry does.
func rangeValue(offset int64) string {
	end := offset - 1
	if end < 0 {
		end = 0
	}

	return "0-" + strconv.FormatInt(end, 10)
}

func writeUploadProgress(w http.ResponseWriter, repo, id string, offset int64, status int) {
	h := w.Header()
	h.Set(headerLocation, uploadPath(repo, id))
	h.Set(headerRange, rangeValue(offset))
	h.Set(headerUploadUUID, id)
	h.Set(headerContentLength, "0")
	w.WriteHeader(status)
}

func writeBlobCreated(w http.ResponseWriter, repo, digest string) {
	h := w.Header()
	h.Set(headerLocation, blobPath(repo, digest))
	h.Set(headerContentDigest, digest)
	h.Set(headerContentLength, "0")
	w.WriteHeader(http.StatusCreated)
}

// serveTags serves GET /v2/<name>/tags/list. Tags come back sorted; n caps
// the page and last resumes after a tag, with a Link header to the next page
// when more remain.
func (d *DataPlane) serveTags(w http.ResponseWriter, r *http.Request, repo string) {
	if r.Method != http.MethodGet {
		writeUnsupported(w)
		return
	}

	images, err := d.reg.ListImages(r.Context(), repo)
	if err != nil {
		writeBackendErr(w, err)
		return
	}

	tags := []string{}
	for i := range images {
		tags = append(tags, images[i].Tags...)
	}

	sort.Strings(tags)

	page, next, ok := paginateTags(w, r.URL.Query(), tags)
	if !ok {
		return
	}

	if next != "" {
		w.Header().Set(headerLink, "<"+v2Prefix+repo+tagsListSuffix+"?"+next+`>; rel="next"`)
	}

	w.Header().Set(headerContentType, contentTypeJSON)
	_ = json.NewEncoder(w).Encode(tagList{Name: repo, Tags: page})
}

// paginateTags applies the n and last query parameters to sorted tags and
// returns the page and, when more remain, the next page's query string.
func paginateTags(w http.ResponseWriter, q url.Values, tags []string) (page []string, next string, ok bool) {
	if last := q.Get("last"); last != "" {
		i := sort.SearchStrings(tags, last)
		for i < len(tags) && tags[i] <= last {
			i++
		}

		tags = tags[i:]
	}

	raw := q.Get("n")
	if raw == "" {
		return tags, "", true
	}

	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		writeOCIError(w, http.StatusBadRequest, codePaginationInvalid, "invalid n "+strconv.Quote(raw), nil)
		return nil, "", false
	}

	if n >= len(tags) {
		return tags, "", true
	}

	page = tags[:n]
	if n > 0 {
		next = url.Values{"n": {raw}, "last": {page[n-1]}}.Encode()
	}

	return page, next, true
}
