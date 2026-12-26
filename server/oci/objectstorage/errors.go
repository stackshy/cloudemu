package objectstorage

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// serviceStatus is the HTTP status of each Object Storage reason, which is also
// the code on the wire.
//
//nolint:gochecknoglobals // a fixed lookup table
var serviceStatus = map[string]int{
	driver.OCIReasonBucketAlreadyExists: http.StatusConflict,
	driver.OCIReasonBucketNotEmpty:      http.StatusConflict,
	driver.OCIReasonBucketNotFound:      http.StatusNotFound,
	driver.OCIReasonObjectNotFound:      http.StatusNotFound,
	driver.OCIReasonIfMatchFailed:       http.StatusPreconditionFailed,
	driver.OCIReasonIfNoneMatchFailed:   http.StatusPreconditionFailed,
}

// writeDriverError reports the Object Storage reason a provider error carries,
// falling back to the shared OCI codec for portable errors.
func writeDriverError(w http.ResponseWriter, r *http.Request, err error) {
	reason := cerrors.ReasonOf(err)
	if status, ok := serviceStatus[reason]; ok {
		ocirest.WriteError(w, r, status, reason, cerrors.Message(err))
		return
	}

	ocirest.WriteDriverError(w, r, err)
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
