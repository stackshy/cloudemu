package gcs

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

const (
	// statusResumeIncomplete (308) tells a resumable client the server has the
	// bytes so far and expects more chunks.
	statusResumeIncomplete = http.StatusPermanentRedirect

	// statusClientClosedRequest is what GCS answers to a canceled resumable upload.
	statusClientClosedRequest = 499

	// rangeTotalUnknown marks a Content-Range whose total ("*") isn't yet known.
	rangeTotalUnknown = -1

	// rangeOpenEnd marks a Content-Range that runs to the end of the body ("N-*").
	rangeOpenEnd = -2
)

// startResumable starts a resumable upload session: it captures the object name
// and insert-time metadata from the POST (JSON body and/or query + upload
// headers) and returns 200 with a Location header giving the session URI the
// client PUTs chunks to.
func (h *Handler) startResumable(w http.ResponseWriter, r *http.Request, bucket string) {
	if h.resumable == nil {
		writeErr(w, cerrors.New(cerrors.Unimplemented, "resumable uploads not supported"))
		return
	}

	meta := h.readResumableMetadata(r)
	q := r.URL.Query()

	// The `name` query parameter overrides the metadata name when both are
	// present (GCS Objects: insert contract), and is the sole source when the
	// init body carries no metadata name.
	name := firstNonEmpty(q.Get("name"), meta.Name)
	if name == "" {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, "name required for resumable upload"))
		return
	}

	attrs := uploadAttrs(&meta)
	if err := withCustomerKey(r, attrs); err != nil {
		writeErr(w, err)
		return
	}

	id, err := h.resumable.StartResumableUpload(r.Context(), &storagedriver.ResumableUpload{
		Bucket:       bucket,
		Key:          name,
		ContentType:  firstNonEmpty(meta.ContentType, r.Header.Get("X-Upload-Content-Type"), contentTypeBinary),
		Metadata:     meta.Metadata,
		Attrs:        *objectACLAttrs(attrs, q.Get("predefinedAcl"), meta.ACL),
		Precondition: parsePrecondition(q),
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	w.Header().Set("Location", selfLink(r, r.URL.Path)+"?uploadType=resumable&upload_id="+url.QueryEscape(id))
	w.WriteHeader(http.StatusOK)
}

// readResumableMetadata parses the optional JSON object metadata carried in
// the resumable init POST body. A missing or unparseable body yields a zero
// value (name/content-type then come from the query and upload headers).
func (*Handler) readResumableMetadata(r *http.Request) uploadMetadata {
	if r.Body == nil {
		return uploadMetadata{}
	}

	raw, err := io.ReadAll(io.LimitReader(r.Body, maxPutBodyBytes))
	if err != nil || len(bytes.TrimSpace(raw)) == 0 {
		return uploadMetadata{}
	}

	var meta uploadMetadata
	if uErr := json.Unmarshal(raw, &meta); uErr != nil {
		return uploadMetadata{}
	}

	return meta
}

// resumeUpload serves a request to a session URI: DELETE cancels the session,
// anything else brings a chunk or asks for the status.
func (h *Handler) resumeUpload(w http.ResponseWriter, r *http.Request, id string) {
	if h.resumable == nil {
		writeErr(w, cerrors.New(cerrors.Unimplemented, "resumable uploads not supported"))
		return
	}

	if r.Method != http.MethodDelete {
		h.uploadResumableChunk(w, r, id)
		return
	}

	if err := h.resumable.CancelResumableUpload(r.Context(), id); err != nil {
		writeErr(w, err)
		return
	}

	w.WriteHeader(statusClientClosedRequest)
}

// uploadResumableChunk adds one Content-Range chunk to its session. Until the
// final chunk it replies 308 Resume Incomplete with a Range header; on the final
// chunk it commits the assembled object through the normal write path and
// replies 200 with the object resource.
func (h *Handler) uploadResumableChunk(w http.ResponseWriter, r *http.Request, id string) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPutBodyBytes))
	if err != nil {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, "could not read chunk body"))
		return
	}

	// A given end is ignored: finality is decided by the stored length
	// reaching the declared total, never by a chunk claiming to carry the last
	// byte (which could arrive after a gap and truncate the object).
	start, end, total, ok := parseContentRange(r.Header.Get("Content-Range"))
	if !ok {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, "malformed Content-Range"))
		return
	}

	stored, err := h.resumable.AppendResumableUpload(r.Context(), id, start, data)
	if err != nil {
		writeErr(w, err)
		return
	}

	// "N-*" streams the rest of the object, so the end of the body is its end.
	if end == rangeOpenEnd && total == rangeTotalUnknown && stored == start+int64(len(data)) {
		total = stored
	}

	if total == rangeTotalUnknown || stored < total {
		writeResumeIncomplete(w, r, stored)
		return
	}

	h.commitResumable(w, r, id)
}

// writeResumeIncomplete signals the client that the bytes so far are stored and
// more chunks are expected. The Go SDK sets "X-GUploader-No-308: yes" asking the
// server to convey this as a 200 carrying an "X-Http-Status-Code-Override: 308"
// header (some HTTP stacks mishandle a bare 308); otherwise a real 308 is sent.
func writeResumeIncomplete(w http.ResponseWriter, r *http.Request, buffered int64) {
	// No Range header means nothing has been stored yet.
	if buffered > 0 {
		w.Header().Set("Range", "bytes=0-"+strconv.FormatInt(buffered-1, 10))
	}

	if strings.EqualFold(r.Header.Get("X-Guploader-No-308"), "yes") {
		w.Header().Set("X-Http-Status-Code-Override", "308")
		w.WriteHeader(http.StatusOK)

		return
	}

	w.WriteHeader(statusResumeIncomplete)
}

// commitResumable closes the session and writes its bytes through the normal
// object-write path.
func (h *Handler) commitResumable(w http.ResponseWriter, r *http.Request, id string) {
	up, data, err := h.resumable.TakeResumableUpload(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}

	withDeclaredHashes(r, &up.Attrs)
	h.storeObject(w, r, up.Bucket, up.Key, up.ContentType, data, up.Metadata, &up.Attrs, up.Precondition)
}

// parseContentRange parses a resumable-upload Content-Range: "bytes start-end/
// total", "bytes start-end/*" (total unknown), "bytes start-*/total" (up to the
// end of the body, end is rangeOpenEnd), or "bytes */total" (a size probe with
// no bytes). total is rangeTotalUnknown for "*"; end is -1 when the range
// numerator is "*". ok is false on a malformed header.
func parseContentRange(header string) (start, end, total int64, ok bool) {
	const prefix = "bytes "

	if !strings.HasPrefix(header, prefix) {
		return 0, 0, 0, false
	}

	spec := strings.TrimPrefix(header, prefix)

	slash := strings.IndexByte(spec, '/')
	if slash < 0 {
		return 0, 0, 0, false
	}

	rangePart, totalPart := spec[:slash], spec[slash+1:]

	total = rangeTotalUnknown
	if totalPart != "*" {
		total, ok = parseNonNegInt64(totalPart)
		if !ok {
			return 0, 0, 0, false
		}
	}

	if rangePart == "*" {
		return 0, rangeTotalUnknown, total, true
	}

	dash := strings.IndexByte(rangePart, '-')
	if dash < 0 {
		return 0, 0, 0, false
	}

	start, ok = parseNonNegInt64(rangePart[:dash])
	if !ok {
		return 0, 0, 0, false
	}

	if rangePart[dash+1:] == "*" {
		return start, rangeOpenEnd, total, true
	}

	end, ok = parseNonNegInt64(rangePart[dash+1:])
	if !ok || end < start {
		return 0, 0, 0, false
	}

	return start, end, total, true
}
