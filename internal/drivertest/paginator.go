package drivertest

import (
	"context"
	"slices"
	"testing"
)

// Pager walks one list a page at a time: More reports whether a page
// remains, Next fetches it and returns the ids of its items.
type Pager struct {
	More func() bool
	Next func() ([]string, error)
}

// SDKPager adapts a paginator of the aws-sdk-go-v2 shape (HasMorePages and
// NextPage) to a Pager; ids picks the item ids out of a page.
func SDKPager[O, Opt any](ctx context.Context, more func() bool, next func(context.Context, ...func(*Opt)) (*O, error),
	ids func(*O) []string,
) Pager {
	return Pager{More: more, Next: func() ([]string, error) {
		out, err := next(ctx)
		if err != nil {
			return nil, err
		}

		return ids(out), nil
	}}
}

// TokenPager walks a list whose SDK has no paginator: page fetches the page
// a token names (nil for the first) and returns its ids and the next token,
// nil or empty at the end.
func TokenPager(page func(token *string) (ids []string, next *string, err error)) Pager {
	var token *string

	done := false

	return Pager{More: func() bool { return !done }, Next: func() ([]string, error) {
		ids, next, err := page(token)
		if err != nil {
			return nil, err
		}

		token, done = next, next == nil || *next == ""

		return ids, nil
	}}
}

// CheckKeyedPages proves a list pages by key, not by offset. It walks a new
// pager to the end (the list must span at least two pages and hold no id
// twice), then walks a second one: after the first page it calls change with
// that page's ids, and the rest of the walk must be exactly the rest of the
// first walk. change removes an item of the first page or adds one that
// sorts before the page's end, so an offset token would skip or repeat an
// item.
func CheckKeyedPages(t *testing.T, newPager func() Pager, change func(first []string)) {
	t.Helper()

	full := walkPages(t, newPager(), nil)
	if len(slices.Compact(slices.Sorted(slices.Values(full)))) != len(full) {
		t.Fatalf("a full walk returned an id twice: %v", full)
	}

	p := newPager()

	first, err := p.Next()
	if err != nil {
		t.Fatalf("first page: %v", err)
	}

	if len(first) == 0 || len(first) >= len(full) || !slices.Equal(first, full[:len(first)]) {
		t.Fatalf("first page %v: want a proper prefix of the full walk %v", first, full)
	}

	change(first)

	if rest := walkPages(t, p, nil); !slices.Equal(rest, full[len(first):]) {
		t.Fatalf("after the change the walk went on with %v, want %v (full walk %v)", rest, full[len(first):], full)
	}
}

// walkPages appends the ids of every page left in p to out.
func walkPages(t *testing.T, p Pager, out []string) []string {
	t.Helper()

	for pages := 0; p.More(); pages++ {
		if pages == maxWalkPages {
			t.Fatalf("paging did not end after %d pages", maxWalkPages)
		}

		ids, err := p.Next()
		if err != nil {
			t.Fatalf("page %d: %v", pages+1, err)
		}

		out = append(out, ids...)
	}

	return out
}

// maxWalkPages bounds a walk, so a token that never ends fails the test.
const maxWalkPages = 1000
