package gcs

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// composeObject handles POST /b/{bucket}/o/{dst}/compose, concatenating the
// named source objects' bytes into the destination.
func (h *Handler) composeObject(w http.ResponseWriter, r *http.Request, bucket, dstKey string) {
	if r.Method != http.MethodPost {
		writeErr(w, cerrors.NewReason(cerrors.Unimplemented, gcprest.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	if h.composer == nil {
		writeErr(w, cerrors.NewReason(cerrors.Unimplemented, gcprest.ReasonMethodNotAllowed, "compose not supported"))
		return
	}

	var body composeRequest
	if !decodeJSON(w, r, &body) {
		return
	}

	srcs := composeSources(body.SourceObjects)

	var (
		contentType string
		metadata    map[string]string
		attrs       = &storagedriver.GCSObjectAttrs{}
	)

	if d := body.Destination; d != nil {
		contentType, metadata = d.ContentType, d.Metadata
		attrs = &storagedriver.GCSObjectAttrs{
			CacheControl: d.CacheControl, ContentEncoding: d.ContentEncoding,
			ContentDisposition: d.ContentDisposition, ContentLanguage: d.ContentLanguage,
			StorageClass: d.StorageClass,
		}
	}

	if err := withCustomerKey(r, attrs); err != nil {
		writeErr(w, err)
		return
	}

	if aclErr := h.checkDestinationACL(r, bucket); aclErr != nil {
		writeErr(w, aclErr)
		return
	}

	prev, replaced := h.objectResourceForEvent(r, bucket, dstKey, nil)

	info, err := h.composer.ComposeWithAttrsGCS(
		r.Context(), bucket, dstKey, srcs, contentType, metadata, attrs, parsePrecondition(r.URL.Query()),
	)
	if err != nil {
		writeErr(w, err)
		return
	}

	t := aclTarget{bucket: bucket, scope: aclScopeObject, object: dstKey}
	if aclErr := h.applyACLRequest(r.Context(), t, r.URL.Query().Get("destinationPredefinedAcl"), nil); aclErr != nil {
		writeErr(w, aclErr)
		return
	}

	resource := toObjectResource(info, bucket, r)
	h.withObjectACL(r, &resource)
	writeResource(w, r, resource)
	h.emitWritten(r, bucket, &resource, &prev, replaced)

	if body.DeleteSourceObjects {
		h.deleteSources(r, bucket, dstKey, srcs)
	}
}

func composeSources(in []composeSource) []storagedriver.GCSComposeSource {
	out := make([]storagedriver.GCSComposeSource, 0, len(in))

	for i := range in {
		src := storagedriver.GCSComposeSource{Key: in[i].Name}

		if in[i].Generation != 0 {
			g := in[i].Generation
			src.Generation = &g
		}

		if p := in[i].ObjectPreconditions; p != nil {
			g := p.IfGenerationMatch
			src.IfGenerationMatch = &g
		}

		out = append(out, src)
	}

	return out
}

// deleteSources removes compose sources after the destination is written; a
// source that cannot be deleted stays.
func (h *Handler) deleteSources(r *http.Request, bucket, dstKey string, srcs []storagedriver.GCSComposeSource) {
	for _, s := range srcs {
		if s.Key != dstKey {
			_ = h.bucket.DeleteObject(r.Context(), bucket, s.Key)
		}
	}
}
