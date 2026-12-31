package objectstorage

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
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

// writePage pages a full listing, in the order of the key id returns, by OCI's limit and page parameters, stamping
// opc-next-page when more remain. An absent limit takes Object Storage's own
// page size of 1000, as ListObjects does.
func writePage[T any](w http.ResponseWriter, r *http.Request, items []T, id func(T) string) {
	limit := listLimit(r)
	if limit <= 0 {
		limit = ocirest.MaxLimit
	}

	page, err := pagination.KeyedPage(items, func(it T) []string { return []string{id(it)} },
		pagination.Ascending, ocirest.Page(r), limit)
	if err != nil {
		ocirest.WriteDriverError(w, r, cerrors.New(cerrors.InvalidArgument, "invalid page token: "+err.Error()))
		return
	}

	if page.Items == nil {
		page.Items = []T{}
	}

	ocirest.SetNextPage(w, page.NextPageToken)
	ocirest.WriteJSON(w, r, http.StatusOK, page.Items)
}
