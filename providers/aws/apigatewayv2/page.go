package apigatewayv2

import (
	"strconv"

	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/services/apigatewayv2/driver"
)

// listPage reads one of an API's sub-collections under its read lock and
// returns the page that in selects.
func listPage[V, T any](
	m *Mock, apiID string, pick func(*apiData) map[string]*V, render func(*V) T,
	less func(a, b T) bool, in *driver.PageInput,
) (items []T, next string, err error) {
	ad, err := m.getAPI(apiID)
	if err != nil {
		return nil, "", err
	}

	src := pick(ad)
	all := make([]T, 0, len(src))

	for _, v := range src {
		all = append(all, render(v))
	}

	return pageOf(all, less, in)
}

// pageInput reads MaxResults and NextToken. size is 0 when MaxResults is
// omitted: the page holds every remaining item.
func pageInput(in *driver.PageInput) (size int, token string, err error) {
	if in == nil {
		return 0, "", nil
	}

	if in.MaxResults != "" {
		n, convErr := strconv.Atoi(in.MaxResults)
		if convErr != nil || n < 1 {
			return 0, "", badRequest("MaxResults must be a positive integer")
		}

		size = n
	}

	return size, in.NextToken, nil
}

// errBadNextToken answers a NextToken the service did not issue.
func errBadNextToken() error { return badRequest("Invalid NextToken specified") }

// pageOf sorts items by less and returns the page that in selects plus the
// next token. An omitted MaxResults returns every remaining item.
func pageOf[T any](items []T, less func(a, b T) bool, in *driver.PageInput) (page []T, next string, err error) {
	size, token, err := pageInput(in)
	if err != nil {
		return nil, "", err
	}

	if size == 0 {
		size = len(items)
	}

	pg, err := pagination.PaginateSorted(items, less, token, max(size, 1))
	if err != nil {
		return nil, "", errBadNextToken()
	}

	page = pg.Items
	if page == nil {
		page = []T{}
	}

	return page, pg.NextPageToken, nil
}
