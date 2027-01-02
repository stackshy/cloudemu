package gcs

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// listSoftDeleted serves objects.list?softDeleted=true.
func (h *Handler) listSoftDeleted(w http.ResponseWriter, r *http.Request, bucket string, opts *storagedriver.ListOptions) {
	if queryBool(r.URL.Query(), "versions") {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, "softDeleted and versions cannot both be set"))
		return
	}

	if h.softDelete == nil {
		writeErr(w, cerrors.New(cerrors.Unimplemented, "soft delete not supported"))
		return
	}

	result, err := h.softDelete.ListSoftDeletedGCS(r.Context(), bucket, opts)
	if err != nil {
		writeErr(w, err)
		return
	}

	out := objectsListResponse{Kind: kindObjects, Prefixes: result.CommonPrefixes, NextPageToken: result.NextPageToken}

	for i := range result.Objects {
		item := toObjectResource(&result.Objects[i], bucket, r)
		if err := h.addListedACL(r, &result.Objects[i], &item); err != nil {
			writeErr(w, err)
			return
		}

		out.Items = append(out.Items, item)
	}

	writeResource(w, r, out)
}

// softDeletedGeneration reads the generation a soft-deleted request must name.
func (h *Handler) softDeletedGeneration(w http.ResponseWriter, r *http.Request) (int64, bool) {
	if h.softDelete == nil {
		writeErr(w, cerrors.New(cerrors.Unimplemented, "soft delete not supported"))
		return 0, false
	}

	gen, err := objectGeneration(r.URL.Query())
	if err != nil {
		writeErr(w, err)
		return 0, false
	}

	if gen == nil {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, gcprest.ReasonRequired, "Required parameter: generation"))
		return 0, false
	}

	return *gen, true
}

// getSoftDeleted serves objects.get?softDeleted=true&generation=N.
func (h *Handler) getSoftDeleted(w http.ResponseWriter, r *http.Request, bucket, key string) {
	if r.URL.Query().Get("alt") == altMedia {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, "The data of a soft-deleted object cannot be read"))
		return
	}

	gen, ok := h.softDeletedGeneration(w, r)
	if !ok {
		return
	}

	info, err := h.softDelete.HeadSoftDeletedGCS(r.Context(), bucket, key, gen)
	if err != nil {
		writeErr(w, err)
		return
	}

	resource := toObjectResource(info, bucket, r)
	h.withObjectACL(r, &resource)
	writeResource(w, r, resource)
}

// restoreObject serves POST /b/{bucket}/o/{obj}/restore.
func (h *Handler) restoreObject(w http.ResponseWriter, r *http.Request, bucket, key string) {
	gen, ok := h.softDeletedGeneration(w, r)
	if !ok {
		return
	}

	pre, err := objectPrecondition(r.URL.Query())
	if err != nil {
		writeErr(w, err)
		return
	}

	info, err := h.softDelete.RestoreObjectGCS(r.Context(), bucket, key, gen, pre)
	if err != nil {
		writeErr(w, err)
		return
	}

	resource := toObjectResource(info, bucket, r)
	h.withObjectACL(r, &resource)
	writeResource(w, r, resource)
}
