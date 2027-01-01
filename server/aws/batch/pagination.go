package batch

import (
	"net/http"
	"slices"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
)

// Batch Describe* ops accept maxResults between 1 and 100. When it is omitted
// they still return at most 100 results plus a nextToken.
const (
	minDescribeResults     = 1
	maxDescribeResults     = 100
	defaultDescribeResults = 100
)

// paginate slices one page out of a result set in the order of the positions
// pos returns. The
// bounds check runs first because pagination.KeyedPage treats 0 as the default.
// It writes a ClientException and returns ok=false on a bad maxResults or
// nextToken. The returned items are never nil so JSON renders an empty array.
func paginate[T any](
	w http.ResponseWriter, items []T, pos func(T) []string, maxResults *int32, nextToken string,
) (page []T, next string, ok bool) {
	limit := defaultDescribeResults

	if maxResults != nil {
		if *maxResults < minDescribeResults || *maxResults > maxDescribeResults {
			writeErr(w, cerrors.New(cerrors.NotFound, "maxResults must be between 1 and 100, got "+strconv.Itoa(int(*maxResults))))

			return nil, "", false
		}

		limit = int(*maxResults)
	}

	p, err := pagination.KeyedPage(items, pos, pagination.Ascending, nextToken, limit)
	if err != nil {
		writeErr(w, cerrors.New(cerrors.NotFound, "invalid nextToken"))

		return nil, "", false
	}

	if p.Items == nil {
		p.Items = []T{}
	}

	return p.Items, p.NextPageToken, true
}

// requestPlace is the position of a resource a Describe request names by one of
// ids or by its ARN: the answer keeps the order of the request. It is the same
// for every resource when the request names none.
func requestPlace(requested []string, ids ...string) string {
	return pagination.IntPosition(int64(slices.IndexFunc(requested, func(ref string) bool {
		return slices.Contains(ids, ref[strings.LastIndexByte(ref, '/')+1:])
	})))
}
