package drivertest

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/pagination"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// Sizes of the listing fixture: 10,000 names in 40 groups of 250, and one
// name next to each group.
const (
	listGroups     = 40
	listGroupNames = 249
	listPageSize   = 100
	listBucket     = "listing"
	listDelimiter  = "/"

	// listCostSlack is what a page may read besides its items: the entry
	// after it and the rest of the last chunk.
	listCostSlack = 130
)

// ListingNames returns the 10,000 names of the listing fixture, in no order.
// Each group g holds a name equal to its own prefix, and has a sibling name
// that sorts right after the group.
func ListingNames() []string {
	names := make([]string, 0, listGroups*(listGroupNames+1))

	for g := range listGroups {
		dir := fmt.Sprintf("logs/g%02d", g)
		names = append(names, dir+"/", dir+"0")

		for i := range listGroupNames - 1 {
			names = append(names, fmt.Sprintf("%s/%03d.txt", dir, i*7%listGroupNames))
		}
	}

	return names
}

// listingCase is one listing of the fixture.
type listingCase struct {
	name, prefix, delimiter string
	limit                   int
}

func listingCases() []listingCase {
	return []listingCase{
		{"All", "", "", listPageSize * 10},
		{"Prefix", "logs/g07/", "", listPageSize},
		{"PrefixInsideName", "logs/g1", "", listPageSize},
		{"Delimiter", "", listDelimiter, listPageSize},
		{"PrefixAndDelimiter", "logs/", listDelimiter, 7},
		{"OneItemPages", "logs/g0", listDelimiter, 1},
		{"NoMatch", "nothing/", listDelimiter, listPageSize},
	}
}

// RunListing fills a bucket with 10,000 objects and checks each listing of it
// page by page against a plain sort and scan of the names. It then deletes and
// adds objects between two pages: the next page goes on in place.
func RunListing(t *testing.T, d storagedriver.Bucket) {
	t.Helper()

	ctx := context.Background()
	names := ListingNames()

	mustCreateBucket(t, d, listBucket)

	for _, n := range names {
		requireNoError(t, d.PutObject(ctx, listBucket, n, []byte("x"), contentTypeText, nil), "PutObject")
	}

	for _, tc := range listingCases() {
		t.Run(tc.name, func(t *testing.T) {
			want := scanListing(names, tc.prefix, tc.delimiter)

			for token, more := "", true; more; {
				page, err := d.ListObjects(ctx, listBucket, storagedriver.ListOptions{
					Prefix: tc.prefix, Delimiter: tc.delimiter, MaxKeys: tc.limit, PageToken: token,
				})
				requireNoError(t, err, "ListObjects")

				n := min(tc.limit, len(want))
				if got := pageNames(page); !slices.Equal(got, want[:n]) {
					t.Fatalf("page after token %q lists %q, want %q", token, got, want[:n])
				}

				want, token, more = want[n:], page.NextPageToken, page.IsTruncated
				if more != (len(want) > 0) || more != (token != "") {
					t.Fatalf("IsTruncated = %v with token %q, and %d items are left", more, token, len(want))
				}
			}
		})
	}

	t.Run("KeepsPlace", func(t *testing.T) { testListingKeepsPlace(t, d) })
}

// testListingKeepsPlace changes the bucket between two pages of a listing.
func testListingKeepsPlace(t *testing.T, d storagedriver.Bucket) {
	t.Helper()

	ctx := context.Background()
	opts := storagedriver.ListOptions{Prefix: "logs/g03/", MaxKeys: listPageSize}

	first, err := d.ListObjects(ctx, listBucket, opts)
	requireNoError(t, err, "ListObjects page 1")

	seen := pageNames(first)
	for _, n := range seen[listPageSize-3:] {
		requireNoError(t, d.DeleteObject(ctx, listBucket, n), "DeleteObject")
	}

	requireNoError(t, d.PutObject(ctx, listBucket, "logs/g03/!first", []byte("x"), contentTypeText, nil), "PutObject")

	opts.PageToken = first.NextPageToken

	second, err := d.ListObjects(ctx, listBucket, opts)
	requireNoError(t, err, "ListObjects page 2")

	want := scanListing(ListingNames(), opts.Prefix, "")[listPageSize : 2*listPageSize]
	if got := pageNames(second); !slices.Equal(got, want) {
		t.Errorf("page 2 lists %q, want %q", got, want)
	}
}

// scanListing is the reference: it sorts every name, keeps those with the
// prefix and rolls up the delimiter.
func scanListing(names []string, prefix, delimiter string) []string {
	sorted := slices.Sorted(slices.Values(names))
	out := []string{}

	for _, n := range sorted {
		rest, ok := strings.CutPrefix(n, prefix)
		if !ok {
			continue
		}

		if head, _, found := strings.Cut(rest, delimiter); delimiter != "" && found {
			n = prefix + head + delimiter
		}

		if len(out) == 0 || out[len(out)-1] != n {
			out = append(out, n)
		}
	}

	return out
}

// pageNames is the objects and common prefixes of a page in name order.
func pageNames(page *storagedriver.ListResult) []string {
	names := slices.Clone(page.CommonPrefixes)
	for i := range page.Objects {
		names = append(names, page.Objects[i].Key)
	}

	slices.SortFunc(names, cmp.Compare[string])

	return names
}

// readCounted is a store that counts the entries its ranges read.
type readCounted[V any] struct {
	pagination.Ranger[V]
	reads int
}

// RangeFrom counts whole chunks, as the store reads them.
func (c *readCounted[V]) RangeFrom(after string, chunk int, fn func(key string, v V) bool) {
	seen := 0

	c.Ranger.RangeFrom(after, chunk, func(key string, v V) bool {
		if seen%chunk == 0 {
			c.reads += chunk
		}

		seen++

		return fn(key, v)
	})
}

// RunListingCost lists the fixture held by objects with page, the function a
// provider answers one ListObjects page with, and bounds the entries each page
// reads by the items it returns.
func RunListingCost[V any](t *testing.T, objects pagination.Ranger[V],
	page func(objects pagination.Ranger[V], opts storagedriver.ListOptions) *storagedriver.ListResult,
) {
	t.Helper()

	for _, tc := range listingCases() {
		t.Run(tc.name, func(t *testing.T) {
			opts := storagedriver.ListOptions{Prefix: tc.prefix, Delimiter: tc.delimiter, MaxKeys: tc.limit}

			for {
				c := &readCounted[V]{Ranger: objects}

				res := page(c, opts)
				if items := len(res.Objects) + len(res.CommonPrefixes); c.reads > items+listCostSlack {
					t.Fatalf("a page of %d items read %d entries of %d", items, c.reads, listGroups*(listGroupNames+1))
				}

				if opts.PageToken = res.NextPageToken; opts.PageToken == "" {
					return
				}
			}
		})
	}
}
