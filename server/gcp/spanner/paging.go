package spanner

import (
	"net/http"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/server/wire/gcpfilter"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

// maxPageSize is the page served when pageSize is absent, zero or larger.
const maxPageSize = 1000

// paginate slices one page out of items, in the order of the key id returns.
// On a malformed token it writes a 400 and returns ok=false.
func paginate[T any](
	w http.ResponseWriter, r *http.Request, items []T, id func(T) string,
) (page []T, next string, ok bool) {
	size, err := strconv.Atoi(r.URL.Query().Get("pageSize"))
	if err != nil || size <= 0 || size > maxPageSize {
		size = maxPageSize
	}

	p, err := pagination.KeyedPage(items, func(it T) []string { return []string{id(it)} },
		pagination.Ascending, r.URL.Query().Get("pageToken"), size)
	if err != nil {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "invalid pageToken"))
		return nil, "", false
	}

	return p.Items, p.NextPageToken, true
}

// parseFilter compiles ?filter over the given top-level fields. On a filter
// that does not parse, or names another field, it writes a 400.
func parseFilter(w http.ResponseWriter, r *http.Request, fields ...string) (*gcpfilter.AIPFilter, bool) {
	expr := r.URL.Query().Get("filter")

	f, err := gcpfilter.CompileAIP(expr, fields...)
	if err != nil {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "invalid filter: "+expr))
		return nil, false
	}

	return f, true
}
