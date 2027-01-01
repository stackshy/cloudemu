// Package gcplist reads GCP list paging parameters and slices a stable page
// out of a result set. Page tokens are keyset cursors: each one carries the
// sort key of the last item returned, and the next page starts strictly after
// it. Items inserted or deleted between pages therefore never repeat an item
// or invalidate the token, as with real GCP cursors.
package gcplist

import (
	"encoding/base64"
	"errors"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// ComputeMaxResults is the Compute Engine default and maximum for maxResults
// (https://cloud.google.com/compute/docs/reference/rest/v1/instances/list).
const ComputeMaxResults = 500

const tokenPrefix = "after:"

var (
	// ErrInvalidMaxResults reports a maxResults that is not an integer in 0..500.
	ErrInvalidMaxResults = errors.New("invalid value for field 'maxResults': must be between 0 and 500")
	// ErrInvalidPageToken reports a pageToken this server did not issue.
	ErrInvalidPageToken = errors.New("invalid value for field 'pageToken': invalid page token")
)

// Params is one parsed page request.
type Params struct {
	Size  int
	Token string
	Order Order
}

// Compute reads the Compute Engine maxResults, pageToken and orderBy query
// parameters. An absent or zero maxResults means the default of 500.
func Compute(q url.Values) (Params, error) {
	order, err := parseOrder(q.Get("orderBy"))
	if err != nil {
		return Params{}, err
	}

	p := Params{Size: ComputeMaxResults, Token: q.Get("pageToken"), Order: order}

	raw := q.Get("maxResults")
	if raw == "" {
		return p, nil
	}

	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 || n > ComputeMaxResults {
		return Params{}, ErrInvalidMaxResults
	}

	if n > 0 {
		p.Size = n
	}

	return p, nil
}

// Page sorts items by p.Order, or by key (keys must be unique) when it is
// unset, and returns the page p selects plus the token for the next page, which
// is empty on the last page. The page is never nil, so an empty list encodes as
// []. A token is rejected when it does not decode or was issued for another
// order.
func Page[T any](items []T, key func(T) string, p Params) (page []T, next string, err error) {
	sorted := make([]keyed[T], len(items))
	for i, it := range items {
		sorted[i] = keyed[T]{key: p.Order.sortKey(it, key(it)), item: it}
	}

	before := func(a, b string) bool { return a < b }
	if p.Order.descending() {
		before = func(a, b string) bool { return a > b }
	}

	sort.SliceStable(sorted, func(i, j int) bool { return before(sorted[i].key, sorted[j].key) })

	start := 0

	if p.Token != "" {
		after, ok := decodeToken(p.Token, p.Order)
		if !ok {
			return nil, "", ErrInvalidPageToken
		}

		start = sort.Search(len(sorted), func(i int) bool { return before(after, sorted[i].key) })
	}

	end := min(start+p.Size, len(sorted))

	page = make([]T, 0, end-start)
	for _, k := range sorted[start:end] {
		page = append(page, k.item)
	}

	if end < len(sorted) && end > start {
		next = encodeToken(sorted[end-1].key, p.Order)
	}

	return page, next, nil
}

// keyed is an item with the key it sorts by.
type keyed[T any] struct {
	key  string
	item T
}

func encodeToken(after string, order Order) string {
	return base64.RawURLEncoding.EncodeToString([]byte(string(order) + tokenPrefix + after))
}

func decodeToken(token string, order Order) (string, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return "", false
	}

	return strings.CutPrefix(string(raw), string(order)+tokenPrefix)
}
