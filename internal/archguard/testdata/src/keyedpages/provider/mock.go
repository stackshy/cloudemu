// archguard:path providers/fixture/svc
package svc

import (
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/services/fixture/driver"
)

type Mock struct {
	items *memstore.Store[*string]
	tags  map[string]string
}

// ListDirect copies the store and pages it by offset in one function.
func (m *Mock) ListDirect(token string) ([]*string, error) { // want
	p, err := pagination.Paginate(m.items.SortedValues(), token, 10)

	return p.Items, err
}

// paginate is a local pager: it reads no store, so it is no site.
func paginate[T any](items []T, token string) ([]T, error) {
	p, err := pagination.PaginateSorted(items, func(a, b T) bool { return false }, token, 10)

	return p.Items, err
}

// ListThroughHelper reads the store and pages through the local pager.
func (m *Mock) ListThroughHelper(token string) ([]*string, error) { // want
	var out []*string

	for _, v := range m.items.All() {
		out = append(out, v)
	}

	return paginate(out, token)
}

// matching reads the store and returns its entries: a reader.
func (m *Mock) matching() []*string {
	var out []*string

	for _, v := range m.items.All() {
		out = append(out, v)
	}

	return out
}

// ListThroughReader gets the entries from a local reader.
func (m *Mock) ListThroughReader(token string) ([]*string, error) { // want
	return paginate(m.matching(), token)
}

// exists scans the store for one entry: a lookup, not a reader.
func (m *Mock) exists(id string) bool {
	for k := range m.items.All() {
		if k == id {
			return true
		}
	}

	return false
}

// ListTags pages one resource's tags after a lookup: no site.
func (m *Mock) ListTags(id, token string) ([]string, error) {
	if !m.exists(id) {
		return nil, nil
	}

	var tags []string
	for k := range m.tags {
		tags = append(tags, k)
	}

	return paginate(tags, token)
}

// ListThroughDriver pages through another package's exported pager.
func (m *Mock) ListThroughDriver(token string) ([]*string, error) { // want
	return driver.PageOrdered(m.matching(), token, 5)
}

// Wrapper calls a site: the site already has the line, so its caller has none.
func (m *Mock) Wrapper(token string) ([]*string, error) {
	return m.ListDirect(token)
}

// ListKeyed pages the store in key order: the fix, no site.
func (m *Mock) ListKeyed(token string) ([]*string, string, error) {
	return pagination.StorePage(m.items, "", token, 10, nil)
}

// ListSorted copies the store for a documented sort order and pages after a
// position: no offset, no site.
func (m *Mock) ListSorted(token string) ([]*string, string, error) {
	return pagination.SortedPage(m.matching(), func(s *string) []string { return []string{*s} }, pagination.Ascending, token, 10)
}

// recurse calls itself: the walk stops.
func (m *Mock) recurse(n int) []*string {
	if n == 0 {
		return nil
	}

	return m.recurse(n - 1)
}
