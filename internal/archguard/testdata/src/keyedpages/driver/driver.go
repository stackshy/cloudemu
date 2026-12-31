// archguard:path services/fixture/driver
package driver

import "github.com/stackshy/cloudemu/v2/internal/pagination"

// PageOrdered pages a slice its caller built: a pager, not a site.
func PageOrdered[T any](items []T, token string, limit int) ([]T, error) {
	p, err := pagination.Paginate(items, token, limit)

	return p.Items, err
}

// wrapped is unexported, so other packages cannot call it.
func wrapped[T any](items []T) ([]T, error) { return PageOrdered(items, "", 1) }
