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
func (h *Handler) startResumable(w http.ResponseWriter, r *http.Request, bucket string, pre storagedriver.GCSPrecondition) {
	if h.resumable == nil {
		writeErr(w, cerrors.New(cerrors.Unimplemented, "resumable uploads not supported"))
		return
	}

	meta, ok := readResumableMetadata(w, r)
	if !ok {
		return
	}

	q := r.URL.Query()

	// The query parameter takes precedence over the metadata name.
	name := firstNonEmpty(q.Get("name"), meta.Name)

	attrs := uploadAttrs(&meta)
	attrs.ContentEncoding = firstNonEmpty(q.Get("contentEncoding"), attrs.ContentEncoding)
	if err := h.withCustomerKey(r, attrs); err != nil {
		writeErr(w, err)
		return
	}

	id, err := h.resumable.StartResumableUpload(r.Context(), &storagedriver.ResumableUpload{
		Bucket:       bucket,
		Key:          name,
		ContentType:  firstNonEmpty(meta.ContentType, r.Header.Get("X-Upload-Content-Type")),
		Metadata:     meta.Metadata,
		Attrs:        *objectACLAttrs(attrs, q.Get("predefinedAcl"), meta.ACL),
		Precondition: pre,
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	w.Header().Set("Location", selfLink(r, r.URL.Path)+"?uploadType=resumable&upload_id="+url.QueryEscape(id))
	w.WriteHeader(http.StatusOK)
}

// readResumableMetadata decodes optional JSON without discarding malformed bodies.
func readResumableMetadata(w http.ResponseWriter, r *http.Request) (uploadMetadata, bool) {
	var meta uploadMetadata

	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPutBodyBytes))
	if err != nil {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, "could not read body: "+err.Error()))
		return meta, false
	}

	if len(bytes.TrimSpace(raw)) > 0 {
		if err = json.Unmarshal(raw, &meta); err != nil {
			writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, reasonParseError, err.Error()))
			return meta, false
		}
	}

	return meta, true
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
		writeErr(w, cerrors.New(cerrors.InvalidArgument, "could not read chunk body: "+err.Error()))
		return
	}

	var chunk *storagedriver.GCSUploadChunk

	if r.Header.Values("Content-Range") != nil {
		raw := r.Header.Get("Content-Range")

		start, end, total, ok := parseContentRange(raw)
		if !ok {
			writeErr(w, cerrors.New(cerrors.InvalidArgument, "malformed Content-Range"))
			return
		}

		// Ranged uploads have separate append and take operations so callers can
		// record and inject failures at either step.
		chunk = &storagedriver.GCSUploadChunk{
			ContentRange: raw, Start: start, End: end, Total: total, OpenEnd: end == rangeOpenEnd, DeferTake: true,
		}
	}

	result, err := h.resumable.AppendResumableChunk(r.Context(), id, chunk, data)
	if err != nil {
		writeErr(w, err)
		return
	}

	if !result.Complete {
		writeResumeIncomplete(w, r, result.Stored)
		return
	}

	up, body := result.Target, result.Data
	if up == nil {
		up, body, err = h.resumable.TakeResumableUpload(r.Context(), id)
		if err != nil {
			writeErr(w, err)
			return
		}
	}

	withDeclaredHashes(r, &up.Attrs)
	h.storeObject(w, r, up.Bucket, up.Key, up.ContentType, body, up.Metadata, &up.Attrs, up.Precondition)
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
