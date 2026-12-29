package networkfirewall

import (
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	nfdriver "github.com/stackshy/cloudemu/v2/services/networkfirewall/driver"
)

const (
	defaultPageSize = 100
	maxPageSize     = 100
)

// pageSize checks the caller's MaxResults (1-100, default 100).
func pageSize(opts nfdriver.ListOptions) (int, error) {
	switch size := opts.MaxResults; {
	case size == 0:
		return defaultPageSize, nil
	case size < 1 || size > maxPageSize:
		return 0, cerrors.Newf(cerrors.InvalidArgument, "MaxResults must be between 1 and %d", maxPageSize)
	default:
		return size, nil
	}
}

// errBadNextToken is the answer to a NextToken the service did not issue: a
// request error, never "page 1".
func errBadNextToken() error { return cerrors.New(cerrors.InvalidArgument, "NextToken is not valid") }

// listStore pages a store in key order with the caller's MaxResults and
// NextToken, keeping the values keep accepts (nil keeps all). The token is
// the last key of the page, so a resource created or deleted between pages
// does not shift the rest.
func listStore[V any](s *memstore.Store[V], opts nfdriver.ListOptions, keep func(V) bool) (page []V, nextToken string, err error) {
	size, err := pageSize(opts)
	if err != nil {
		return nil, "", err
	}

	var keepKey func(string, V) bool
	if keep != nil {
		keepKey = func(_ string, v V) bool { return keep(v) }
	}

	page, nextToken, err = pagination.StorePage(s, "", opts.NextToken, size, keepKey)
	if err != nil {
		return nil, "", errBadNextToken()
	}

	return page, nextToken, nil
}

// sortedPage pages items in the order of their positions (a time, then the
// id) with the caller's MaxResults and NextToken.
func sortedPage[T any](items []T, pos func(T) []string, opts nfdriver.ListOptions) (page []T, nextToken string, err error) {
	size, err := pageSize(opts)
	if err != nil {
		return nil, "", err
	}

	page, nextToken, err = pagination.SortedPage(items, pos, pagination.Ascending, opts.NextToken, size)
	if err != nil {
		return nil, "", errBadNextToken()
	}

	return page, nextToken, nil
}
