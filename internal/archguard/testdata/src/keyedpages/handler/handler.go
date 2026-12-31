// archguard:path server/aws/fixture
package fixture

import "github.com/stackshy/cloudemu/v2/internal/pagination"

// list pages a list of the driver by offset.
func list(items []string, token string) ([]string, error) { // want
	p, err := pagination.Paginate(items, token, 10)

	return p.Items, err
}

// listSorted names the pager without a store read.
func listSorted(items []string, token string) ([]string, error) { // want
	page := pagination.PaginateSorted[string]
	p, err := page(items, func(a, b string) bool { return a < b }, token, 10)

	return p.Items, err
}

// listKeyed pages after the last item: the fix, no site.
func listKeyed(items []string, token string) ([]string, error) {
	p, err := pagination.KeyedPage(items, func(s string) []string { return []string{s} }, pagination.Ascending, token, 10)

	return p.Items, err
}
