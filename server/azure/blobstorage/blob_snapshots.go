package blobstorage

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurestorage"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// The query parameters that name one record of a blob in place of the live one.
const (
	paramSnapshot  = "snapshot"
	paramVersionID = "versionid"
)

// checkRecord refuses a request that names a snapshot or a version for an
// operation that would act on the live blob.
func (h *Handler) checkRecord(r *http.Request, container, blob string) error {
	q := r.URL.Query()
	snapshot, versionID := q.Get(paramSnapshot), q.Get(paramVersionID)

	if snapshot == "" && versionID == "" {
		return nil
	}

	comp := q.Get("comp")
	reads, takes := readsRecord(r.Method, comp), takesRecord(r.Method, comp)

	switch {
	case snapshot != "" && versionID != "", !reads && !takes:
		return cerrors.NewReason(cerrors.Unimplemented, azurestorage.ReasonUnsupportedQueryParameter,
			"this operation does not take these snapshot and versionid parameters")
	case reads:
		return nil
	}

	// The current version is the live blob.
	if info, err := h.bucket.HeadObject(r.Context(), container, blob); err == nil && versionID != "" && info.VersionID == versionID {
		return nil
	}

	return cerrors.New(cerrors.Unimplemented, "this operation is not supported on a snapshot or an earlier version")
}

// readsRecord reports whether the handler of an operation acts on the snapshot
// or version of the request.
func readsRecord(method, comp string) bool {
	switch method {
	case http.MethodHead:
		return true
	case http.MethodGet:
		return !takesRecord(method, comp)
	case http.MethodDelete:
		return comp != compImmutabilityPolicies
	}

	return false
}

// takesRecord reports whether Azure has the sub-operation comp for a snapshot
// or a version, where the handler knows only the live blob.
func takesRecord(method, comp string) bool {
	switch comp {
	case compTags:
		return method != http.MethodDelete
	case compBlockList, compPageList:
		return method == http.MethodGet
	case compTier, compLegalHold:
		return method == http.MethodPut
	case compImmutabilityPolicies:
		return method != http.MethodGet
	}

	return false
}

// headBlobSnapshot returns the headers of one snapshot (HEAD ?snapshot=…).
func (h *Handler) headBlobSnapshot(w http.ResponseWriter, r *http.Request, container, blob, snapshot string) {
	ext, ok := h.bucket.(storagedriver.AzureBlobExtensions)
	if !ok {
		writeErr(w, cerrors.New(cerrors.Unimplemented, "snapshots not supported"))
		return
	}

	obj, err := ext.GetBlobSnapshot(r.Context(), container, blob, snapshot)
	if err != nil {
		h.writeBlobErr(w, r, container, err)
		return
	}

	w.Header().Set("X-Ms-Snapshot", snapshot)
	writeBlobHeaders(w, &obj.Info, obj.Info.Size)
	w.WriteHeader(http.StatusOK)
}

// deleteBlobSnapshot serves DELETE /{container}/{blob}?snapshot=…, which
// removes one snapshot. The lease of the blob does not guard it.
func (h *Handler) deleteBlobSnapshot(w http.ResponseWriter, r *http.Request, container, blob, snapshot string) {
	ext, ok := h.bucket.(storagedriver.AzureBlobExtensions)
	if !ok {
		writeErr(w, cerrors.New(cerrors.Unimplemented, "snapshots not supported"))
		return
	}

	if c := writeConditionsOf(r); !c.empty() {
		obj, err := ext.GetBlobSnapshot(r.Context(), container, blob, snapshot)
		if err == nil {
			err = evalWriteConditions(c, obj.Info.ETag, obj.Info.LastModified, true, false)
		}

		if err != nil {
			h.writeBlobErr(w, r, container, err)
			return
		}
	}

	if err := ext.DeleteBlobSnapshot(r.Context(), container, blob, snapshot, r.Header.Get("X-Ms-Delete-Snapshots")); err != nil {
		h.writeBlobErr(w, r, container, err)
		return
	}

	w.WriteHeader(http.StatusAccepted)
}
