package objectstorage

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// TestListing pages 10,000 objects by prefix and delimiter.
func TestListing(t *testing.T) {
	m := New(config.NewOptions())
	drivertest.RunListing(t, m)

	bkt, _ := m.buckets.Get("listing")
	drivertest.RunListingCost(t, bkt.objects, func(objects pagination.Ranger[*objectData], opts driver.ListOptions) *driver.ListResult {
		page := pageObjects(objects, &opts)

		return &driver.ListResult{
			Objects: make([]driver.ObjectInfo, len(page.Items)), CommonPrefixes: page.Prefixes, NextPageToken: page.Next,
		}
	})
}

// TestListingStart starts a page at an object name, inclusive, whether or not
// an object has it, and names the first object of the next page.
func TestListingStart(t *testing.T) {
	ctx := t.Context()
	m := New(config.NewOptions())

	require.NoError(t, m.CreateBucket(ctx, "b"))

	for _, k := range []string{"a", "b", "d/1", "d/2", "e"} {
		require.NoError(t, m.PutObject(ctx, "b", k, []byte("x"), "text/plain", nil))
	}

	tests := []struct {
		name string
		opts driver.ListOptions
		want []string
		next string
	}{
		{"an object", driver.ListOptions{PageToken: "b", MaxKeys: 2}, []string{"b", "d/1"}, "d/2"},
		{"no object of that name", driver.ListOptions{PageToken: "c", MaxKeys: 1}, []string{"d/1"}, "d/2"},
		{"next page is a prefix", driver.ListOptions{Delimiter: "/", MaxKeys: 2}, []string{"a", "b"}, "d/1"},
		{"at a prefix", driver.ListOptions{Delimiter: "/", PageToken: "d/1", MaxKeys: 1}, []string{"d/"}, "e"},
		{"before the prefix", driver.ListOptions{Prefix: "d/", PageToken: "a"}, []string{"d/1", "d/2"}, ""},
		{"past the end", driver.ListOptions{PageToken: "{"}, nil, ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res, err := m.ListObjects(ctx, "b", tc.opts)
			require.NoError(t, err)

			got := slices.Clone(res.CommonPrefixes)
			for i := range res.Objects {
				got = append(got, res.Objects[i].Key)
			}

			if slices.Sort(got); !slices.Equal(got, tc.want) || res.NextPageToken != tc.next {
				t.Errorf("listed %q and next %q, want %q and %q", got, res.NextPageToken, tc.want, tc.next)
			}
		})
	}
}
