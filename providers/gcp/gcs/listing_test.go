package gcs

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// TestListing pages 10,000 objects by prefix and delimiter.
func TestListing(t *testing.T) {
	m := newTestMock()
	drivertest.RunListing(t, m)

	bkt, _ := m.buckets.Get("listing")
	drivertest.RunListingCost(t, bkt.objects, func(objects pagination.Ranger[*gcsObject], opts driver.ListOptions) *driver.ListResult {
		res, err := listPage(objects, &opts)
		requireNoError(t, err)

		return res
	})
}

// TestListingGenerations pages the generations of a versioned bucket: names
// in order, the generations of one name oldest first, and a page may end
// inside a name.
func TestListingGenerations(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	requireNoError(t, m.CreateBucket(ctx, "gens"))
	requireNoError(t, m.SetBucketVersioning(ctx, "gens", true))

	for _, k := range []string{"a", "a", "a", "d/1", "d/2", "d/2", "e", "gone"} {
		requireNoError(t, m.PutObject(ctx, "gens", k, []byte("x"), "text/plain", nil))
	}

	requireNoError(t, m.DeleteObject(ctx, "gens", "gone"))

	list := func(opts driver.ListOptions) (items []string, next string) {
		t.Helper()

		page, err := m.ListObjectGenerations(ctx, "gens", opts)
		requireNoError(t, err)

		items = slices.Clone(page.CommonPrefixes)
		for i := range page.Objects {
			items = append(items, fmt.Sprintf("%s#%d", page.Objects[i].Key, page.Objects[i].Generation))
		}

		slices.Sort(items)

		if page.IsTruncated != (page.NextPageToken != "") || len(items) > opts.MaxKeys {
			t.Fatalf("page of %d holds %q, truncated %v, token %q", opts.MaxKeys, items, page.IsTruncated, page.NextPageToken)
		}

		return items, page.NextPageToken
	}

	for _, delimiter := range []string{"", "/"} {
		want, _ := list(driver.ListOptions{Delimiter: delimiter, MaxKeys: 100})
		if n := map[string]int{"": 8, "/": 6}[delimiter]; len(want) != n {
			t.Fatalf("delimiter %q lists %q, want %d items", delimiter, want, n)
		}

		for limit := 1; limit < len(want); limit++ {
			var got []string

			opts := driver.ListOptions{Delimiter: delimiter, MaxKeys: limit}

			for {
				items, next := list(opts)
				got = append(got, items...)

				if opts.PageToken = next; next == "" {
					break
				}
			}

			if !slices.Equal(got, want) {
				t.Errorf("delimiter %q, pages of %d list %q, want %q", delimiter, limit, got, want)
			}
		}
	}

	for _, token := range []string{"not a token", pagination.EncodeKey("short")} {
		if _, err := m.ListObjectGenerations(ctx, "gens", driver.ListOptions{PageToken: token}); err == nil {
			t.Errorf("token %q was accepted", token)
		}
	}
}
