package efs

import (
	"net/http"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
)

// defaultPageSize is the page size EFS applies when MaxItems/MaxResults is
// absent or non-positive on a Describe request.
const defaultPageSize = 100

// parseMax reads a positive page-size query value (MaxItems/MaxResults),
// falling back to def when the value is missing or not a positive integer.
func parseMax(raw string, def int) int {
	if raw == "" {
		return def
	}

	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return def
	}

	return n
}

// respondPaged renders a paginated EFS Describe response. When listErr is nil it
// sorts items by id, slices the page named by token, maps each element
// to its wire shape with toWire, and writes the JSON built by build. A driver
// error is surfaced via writeErr; a malformed token is an EFS BadRequest. In
// either error case no success response is written.
func respondPaged[T, W any](
	w http.ResponseWriter, items []T, listErr error, id func(*T) string, token string, maxItems int,
	toWire func(*T) W, build func(out []W, next string) any,
) {
	if listErr != nil {
		writeErr(w, listErr)
		return
	}

	page, err := pagination.KeyedPage(items, func(it T) []string { return []string{id(&it)} }, pagination.Ascending, token, maxItems)
	if err != nil {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, "invalid pagination token"))
		return
	}

	out := make([]W, 0, len(page.Items))
	for i := range page.Items {
		out = append(out, toWire(&page.Items[i]))
	}

	writeJSON(w, build(out, page.NextPageToken))
}
