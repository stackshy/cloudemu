package objectstorage

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// errorTable holds the Object Storage codes that differ from the shared ones.
// https://docs.oracle.com/en-us/iaas/Content/API/References/apierrors.htm
func errorTable() wire.Table[ocirest.Entry] {
	return ocirest.Errors().With(wire.Table[ocirest.Entry]{Reasons: map[string]ocirest.Entry{
		driver.OCIReasonBucketExists:   {Status: http.StatusConflict, Code: "BucketAlreadyExists"},
		driver.OCIReasonBucketInUse:    {Status: http.StatusConflict, Code: "BucketNotEmpty"},
		driver.OCIReasonBucketMissing:  {Status: http.StatusNotFound, Code: "BucketNotFound"},
		driver.OCIReasonObjectMissing:  {Status: http.StatusNotFound, Code: "ObjectNotFound"},
		driver.OCIReasonETagMismatch:   {Status: http.StatusPreconditionFailed, Code: codeIfMatchFailed},
		driver.OCIReasonAlreadyPresent: {Status: http.StatusPreconditionFailed, Code: "IfNoneMatchFailed"},
	}})
}

func writeDriverError(w http.ResponseWriter, r *http.Request, err error) {
	ocirest.WriteDriverErrorFrom(w, r, errorTable(), err)
}

// writePage pages a full listing by OCI's limit and page parameters, stamping
// opc-next-page when more remain. An absent limit takes Object Storage's own
// page size of 1000, as ListObjects does.
func writePage[T any](w http.ResponseWriter, r *http.Request, items []T) {
	writePageAs(w, r, items, func(page []T) any { return page })
}

// writePageAs is writePage for a listing wrapped in an envelope.
func writePageAs[T any](w http.ResponseWriter, r *http.Request, items []T, wrap func([]T) any) {
	limit := listLimit(r)
	if limit <= 0 {
		limit = ocirest.MaxLimit
	}

	page, err := pagination.Paginate(items, ocirest.Page(r), limit)
	if err != nil {
		ocirest.WriteError(w, r, http.StatusBadRequest, codeInvalidParameter, "invalid page token: "+err.Error())
		return
	}

	if page.Items == nil {
		page.Items = []T{}
	}

	ocirest.SetNextPage(w, page.NextPageToken)
	ocirest.WriteJSON(w, r, http.StatusOK, wrap(page.Items))
}
