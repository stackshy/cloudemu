package gcs

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

const copySourceHeaderPrefix = "X-Goog-Copy-Source-Encryption-"

// copyObject handles /b/{src}/o/{srcObj}/{rewriteTo|copyTo}/b/{dst}/o/{dstObj}.
func (h *Handler) copyObject(
	w http.ResponseWriter, r *http.Request, srcBucket, srcKey string, tail []string, rewrite bool,
) {
	if len(tail) < pathBOObj || tail[0] != "b" || tail[2] != "o" {
		writeError(w, http.StatusBadRequest, "invalid", "malformed copy target")
		return
	}

	if h.rewriter == nil {
		writeError(w, http.StatusNotImplemented, "notImplemented", "copy not supported")
		return
	}

	req := &storagedriver.GCSRewriteRequest{
		SrcBucket: srcBucket, SrcKey: srcKey,
		DstBucket: tail[1], DstKey: strings.Join(tail[3:], "/"),
	}

	if !decodeRewrite(w, r, req, rewrite) {
		return
	}

	if aclErr := h.checkDestinationACL(r, req.DstBucket); aclErr != nil {
		writeErr(w, aclErr)
		return
	}

	prev, replaced := h.objectResourceForEvent(r, req.DstBucket, req.DstKey, nil)

	res, err := h.rewriter.RewriteObjectGCS(r.Context(), req)
	if err != nil {
		writePreconditionOrErr(w, err)
		return
	}

	if !res.Done {
		writeJSON(w, http.StatusOK, rewriteResponse(res, nil))
		return
	}

	h.finishCopy(w, r, req, res, rewrite, &prev, replaced)
}

// finishCopy applies the destination ACL, answers with the new object and
// emits its events.
func (h *Handler) finishCopy(
	w http.ResponseWriter, r *http.Request, req *storagedriver.GCSRewriteRequest,
	res *storagedriver.GCSRewriteResult, rewrite bool, prev *objectResource, replaced bool,
) {
	t := aclTarget{bucket: req.DstBucket, scope: aclScopeObject, object: req.DstKey}
	if aclErr := h.applyACLRequest(r.Context(), t, r.URL.Query().Get("destinationPredefinedAcl"), nil); aclErr != nil {
		writeErr(w, aclErr)
		return
	}

	resource := toObjectResource(res.Object, req.DstBucket, r)
	h.withObjectACL(r, &resource)

	if req.DestinationKeySHA256 != "" {
		showHashes(&resource, res.Object)
	}

	if rewrite {
		writeJSON(w, http.StatusOK, rewriteResponse(res, &resource))
	} else {
		writeJSON(w, http.StatusOK, resource)
	}

	h.emitWritten(r, req.DstBucket, &resource, prev, replaced)
}

// rewriteResponse builds the storage#rewriteResponse body; resource is nil
// while the rewrite is incomplete.
func rewriteResponse(res *storagedriver.GCSRewriteResult, resource *objectResource) map[string]any {
	out := map[string]any{
		"kind":                "storage#rewriteResponse",
		"totalBytesRewritten": strconv.FormatInt(res.BytesRewritten, 10),
		"objectSize":          strconv.FormatInt(res.ObjectSize, 10),
		"done":                res.Done,
	}

	if resource != nil {
		out["resource"] = resource
	} else {
		out["rewriteToken"] = encodeRewriteToken(res.SourceGeneration, res.BytesRewritten)
	}

	return out
}

// decodeRewrite reads the preconditions, keys, token and destination metadata
// of a copy into req, writing the error response on failure.
func decodeRewrite(w http.ResponseWriter, r *http.Request, req *storagedriver.GCSRewriteRequest, rewrite bool) bool {
	q := r.URL.Query()

	maxBytes, err := decodeRewriteConditions(q, req)
	if err != nil {
		writePreconditionOrErr(w, err)
		return false
	}

	if req.SourceKeySHA256, err = parseCustomerKey(r.Header, copySourceHeaderPrefix); err != nil {
		writeErr(w, err)
		return false
	}

	if req.DestinationKeySHA256, err = parseCustomerKey(r.Header, encryptionHeaderPrefix); err != nil {
		writeErr(w, err)
		return false
	}

	if rewrite {
		if maxBytes != nil {
			req.MaxBytesPerCall = *maxBytes
		}

		if token := q.Get("rewriteToken"); token != "" {
			gen, offset, ok := decodeRewriteToken(token)
			if !ok {
				writeError(w, http.StatusBadRequest, "invalid", "Invalid rewrite token")
				return false
			}

			req.SourceGeneration, req.Offset = &gen, offset
		}
	}

	return decodeRewriteBody(w, r, req)
}

// decodeRewriteConditions reads the source generation and the source and
// destination preconditions into req, and returns maxBytesRewrittenPerCall.
func decodeRewriteConditions(q url.Values, req *storagedriver.GCSRewriteRequest) (maxBytes *int64, err error) {
	if req.DestinationPre, err = objectPrecondition(q); err != nil {
		return nil, err
	}

	err = readInt64Params(q,
		int64Param{"ifSourceGenerationMatch", &req.SourcePre.IfGenerationMatch},
		int64Param{"ifSourceGenerationNotMatch", &req.SourcePre.IfGenerationNotMatch},
		int64Param{"ifSourceMetagenerationMatch", &req.SourcePre.IfMetagenerationMatch},
		int64Param{"ifSourceMetagenerationNotMatch", &req.SourcePre.IfMetagenerationNotMatch},
		int64Param{"sourceGeneration", &req.SourceGeneration},
		int64Param{"maxBytesRewrittenPerCall", &maxBytes},
	)

	return maxBytes, err
}

// decodeRewriteBody applies the destination object resource in the body.
func decodeRewriteBody(w http.ResponseWriter, r *http.Request, req *storagedriver.GCSRewriteRequest) bool {
	raw, ok := readBody(w, r)
	if !ok {
		return false
	}

	if strings.TrimSpace(string(raw)) == "" {
		return true
	}

	var meta uploadMetadata
	if err := json.Unmarshal(raw, &meta); err != nil {
		writeError(w, http.StatusBadRequest, "parseError", err.Error())
		return false
	}

	req.StorageClass = meta.StorageClass

	// Holds, ACL and retention come only from the body.
	extra := objectACLAttrs(uploadAttrs(&meta), "", meta.ACL)
	req.TemporaryHold, req.EventBasedHold = extra.TemporaryHold, extra.EventBasedHold
	req.Retention, req.ACLJSON = extra.Retention, extra.ACLJSON

	edits := meta.ContentType + meta.CacheControl + meta.ContentEncoding + meta.ContentDisposition + meta.ContentLanguage
	if edits != "" || meta.Metadata != nil {
		req.Override = uploadAttrs(&meta)
		req.ContentType, req.Metadata = meta.ContentType, meta.Metadata
	}

	return true
}

func encodeRewriteToken(generation, offset int64) string {
	return base64.RawURLEncoding.EncodeToString(
		[]byte(strconv.FormatInt(generation, 10) + ":" + strconv.FormatInt(offset, 10)))
}

func decodeRewriteToken(token string) (generation, offset int64, ok bool) {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return 0, 0, false
	}

	gen, off, found := strings.Cut(string(raw), ":")
	if !found {
		return 0, 0, false
	}

	generation, ok = parseNonNegInt64(gen)
	if !ok {
		return 0, 0, false
	}

	offset, ok = parseNonNegInt64(off)

	return generation, offset, ok
}
