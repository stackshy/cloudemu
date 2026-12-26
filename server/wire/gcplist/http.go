package gcplist

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/gcpfilter"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

// listQuery parses the filter, orderBy, maxResults and pageToken parameters
// every
// Compute Engine list accepts. On a bad value it writes 400 and returns false.
func listQuery(w http.ResponseWriter, r *http.Request) (*gcpfilter.Filter, Params, bool) {
	q := r.URL.Query()

	f, err := gcpfilter.Compile(q.Get("filter"))
	if err != nil {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid",
			"Invalid value for field 'filter': '"+q.Get("filter")+"'. Invalid list filter expression.")

		return nil, Params{}, false
	}

	p, err := Compute(q)
	if err != nil {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", err.Error())
		return nil, Params{}, false
	}

	return f, p, true
}

// entry is a list item with the key it is sorted by.
type entry[T any] struct {
	item T
	key  string
}

// filterPage returns the page of items the request's filter, orderBy,
// maxResults and pageToken select. object is the resource of an item, and key
// its unique default sort key.
func filterPage[T any](
	w http.ResponseWriter, r *http.Request, items []T, object func(T) any, key func(T) string,
) (page []T, next string, ok bool) {
	f, p, ok := listQuery(w, r)
	if !ok {
		return nil, "", false
	}

	kept := make([]entry[T], 0, len(items))

	for _, it := range items {
		if !f.Match(object(it)) {
			continue
		}

		e := entry[T]{item: it, key: key(it)}
		if p.ByCreated {
			e.key = created(object(it)) + "\x00" + e.key
		}

		kept = append(kept, e)
	}

	selected, next, err := Page(kept, func(e entry[T]) string { return e.key }, p)
	if err != nil {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", err.Error())
		return nil, "", false
	}

	page = make([]T, 0, len(selected))
	for _, e := range selected {
		page = append(page, e.item)
	}

	return page, next, true
}

// FilterPage applies the request's filter to items and returns the requested
// page, ordered by name unless the request has an orderBy, plus the next page
// token.
func FilterPage[T any](
	w http.ResponseWriter, r *http.Request, items []T, name func(T) string,
) (page []T, next string, ok bool) {
	return filterPage(w, r, items, func(it T) any { return it }, name)
}

// Scoped is one aggregated-list entry with its "zones/{zone}" or
// "regions/{region}" key.
type Scoped[T any] struct {
	Scope string
	Item  T
}

// AggregatedPage filters and pages an aggregated list across all scopes, in
// scope then name order unless the request has an orderBy, and regroups the
// page by scope.
func AggregatedPage[T any](
	w http.ResponseWriter, r *http.Request, items []Scoped[T], name func(T) string,
) (grouped map[string][]T, next string, ok bool) {
	page, next, ok := filterPage(w, r, items, func(s Scoped[T]) any { return s.Item },
		func(s Scoped[T]) string { return s.Scope + "\x00" + name(s.Item) })
	if !ok {
		return nil, "", false
	}

	grouped = make(map[string][]T)
	for _, s := range page {
		grouped[s.Scope] = append(grouped[s.Scope], s.Item)
	}

	return grouped, next, true
}
