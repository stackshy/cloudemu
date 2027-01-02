package gcplist

import (
	"net/url"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcpfilter"
)

// PageSize parses the pageSize of a query parameter or JSON body, an int32.
// Absent or zero means def.
func PageSize(raw string, def int) (int, error) {
	if raw == "" {
		return def, nil
	}

	n, err := strconv.ParseInt(raw, 10, 32)
	if err != nil || n < 0 {
		return 0, cerrors.Newf(cerrors.InvalidArgument, "invalid pageSize %q: must be a non-negative integer", raw)
	}

	if n == 0 {
		return def, nil
	}

	return int(n), nil
}

// AIP returns the page of items that the filter, pageSize and pageToken
// parameters of q select, sorted by key, and the token of the next page. The
// filter may only name filterFields. Without a pageSize the page holds every
// result.
func AIP[T any](
	items []T, key func(T) string, fields func(T) map[string]any, q url.Values, filterFields ...string,
) (page []T, next string, err error) {
	filter, err := gcpfilter.CompileAIP(q.Get("filter"), filterFields...)
	if err != nil {
		return nil, "", cerrors.Newf(cerrors.InvalidArgument,
			"invalid filter %q; supported fields: %s", q.Get("filter"), strings.Join(filterFields, ", "))
	}

	size, err := PageSize(q.Get("pageSize"), len(items))
	if err != nil {
		return nil, "", err
	}

	kept := make([]T, 0, len(items))

	for _, item := range items {
		if filter.Match(fields(item)) {
			kept = append(kept, item)
		}
	}

	page, next, err = Page(kept, key, Params{Size: size, Token: q.Get("pageToken")})
	if err != nil {
		return nil, "", cerrors.New(cerrors.InvalidArgument, err.Error())
	}

	return page, next, nil
}
