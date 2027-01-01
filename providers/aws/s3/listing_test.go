package s3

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
	drivertest.RunListingCost(t, bkt.objects, func(objects pagination.Ranger[*s3Object], opts driver.ListOptions) *driver.ListResult {
		after, err := pagination.DecodeKey(opts.PageToken)
		requireNoError(t, err)

		return listPage(objects, &opts, after, m.opts.Clock.Now())
	})
}

func newListingMock(t *testing.T, keys ...string) *Mock {
	t.Helper()

	m := newTestMock()
	ctx := context.Background()
	requireNoError(t, m.CreateBucket(ctx, "b"))

	for _, k := range keys {
		requireNoError(t, m.PutObject(ctx, "b", k, []byte("x"), "text/plain", nil))
	}

	return m
}

func listed(res *driver.ListResult) []string {
	out := slices.Clone(res.CommonPrefixes)
	for i := range res.Objects {
		out = append(out, res.Objects[i].Key)
	}

	slices.Sort(out)

	return out
}

func TestListObjectsLimitsAndResume(t *testing.T) {
	m := newListingMock(t, "a", "b", "p/1", "p/2", "q")

	tests := []struct {
		name      string
		opts      driver.ListOptions
		want      []string
		truncated bool
	}{
		{"default", driver.ListOptions{}, []string{"a", "b", "p/1", "p/2", "q"}, false},
		{"explicit zero", driver.ListOptions{MaxKeysSet: true}, nil, false},
		{"one", driver.ListOptions{MaxKeys: 1, MaxKeysSet: true}, []string{"a"}, true},
		{"above the cap", driver.ListOptions{MaxKeys: 1001, MaxKeysSet: true}, []string{"a", "b", "p/1", "p/2", "q"}, false},
		{"start after", driver.ListOptions{StartAfter: "b"}, []string{"p/1", "p/2", "q"}, false},
		{"start after a missing key", driver.ListOptions{StartAfter: "c"}, []string{"p/1", "p/2", "q"}, false},
		{"prefix counts toward the limit", driver.ListOptions{Delimiter: "/", MaxKeys: 3}, []string{"a", "b", "p/"}, true},
		{"after a common prefix", driver.ListOptions{Delimiter: "/", StartAfter: "p/"}, []string{"q"}, false},
		{"after a key inside a group", driver.ListOptions{Delimiter: "/", StartAfter: "p/1"}, []string{"q"}, false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res, err := m.ListObjects(context.Background(), "b", tc.opts)
			requireNoError(t, err)

			if got := listed(res); !slices.Equal(got, tc.want) {
				t.Errorf("listed %v, want %v", got, tc.want)
			}

			assertEqual(t, tc.truncated, res.IsTruncated)
		})
	}
}

func TestListObjectsCapsPagesAt1000(t *testing.T) {
	keys := make([]string, 0, 1002)
	for i := range 1002 {
		keys = append(keys, fmt.Sprintf("k%04d", i))
	}

	m := newListingMock(t, keys...)

	res, err := m.ListObjects(context.Background(), "b", driver.ListOptions{MaxKeys: 5000, MaxKeysSet: true})
	requireNoError(t, err)
	assertEqual(t, 1000, len(res.Objects))
	assertEqual(t, true, res.IsTruncated)
}

// A token names the last key returned, so deleting a page before asking for the
// next one skips nothing.
func TestListObjectsTokenSurvivesDeletes(t *testing.T) {
	m := newListingMock(t, "a", "b", "c", "d")
	ctx := context.Background()

	first, err := m.ListObjects(ctx, "b", driver.ListOptions{MaxKeys: 2})
	requireNoError(t, err)
	requireNoError(t, m.DeleteObject(ctx, "b", "a"))
	requireNoError(t, m.DeleteObject(ctx, "b", "b"))

	next, err := m.ListObjects(ctx, "b", driver.ListOptions{MaxKeys: 2, PageToken: first.NextPageToken})
	requireNoError(t, err)

	if got := listed(next); !slices.Equal(got, []string{"c", "d"}) {
		t.Errorf("second page = %v, want [c d]", got)
	}

	_, err = m.ListObjects(ctx, "b", driver.ListOptions{PageToken: "bm90LW91cnM="})
	assertError(t, err, true)
}

func versionItems(res *driver.VersionListResult) []string {
	out := slices.Clone(res.CommonPrefixes)
	for i := range res.Versions {
		out = append(out, res.Versions[i].Key+"@"+res.Versions[i].VersionID)
	}

	return out
}

// Emptying a versioned bucket deletes each page before asking for the next.
func TestListObjectVersionsPagesWhileDeleting(t *testing.T) {
	m := newListingMock(t)
	ctx := context.Background()
	requireNoError(t, m.SetBucketVersioning(ctx, "b", true))

	for _, k := range []string{"a", "a", "a", "b", "b"} {
		requireNoError(t, m.PutObject(ctx, "b", k, []byte("x"), "text/plain", nil))
	}

	opts := driver.ListOptions{MaxKeys: 2}
	deleted := 0

	for {
		page, err := m.ListObjectVersions(ctx, "b", opts)
		requireNoError(t, err)

		for i := range page.Versions {
			_, _, err = m.DeleteObjectVersion(ctx, "b", page.Versions[i].Key, page.Versions[i].VersionID)
			requireNoError(t, err)

			deleted++
		}

		if !page.IsTruncated {
			break
		}

		opts.KeyMarker, opts.VersionIDMarker = page.NextKeyMarker, page.NextVersionIDMarker
	}

	assertEqual(t, 5, deleted)
}

func TestListObjectVersionsPrefixesAndErrors(t *testing.T) {
	m := newListingMock(t, "a", "p/1", "p/2", "q")
	ctx := context.Background()

	var got []string

	opts := driver.ListOptions{Delimiter: "/", MaxKeys: 1}

	for range 10 {
		page, err := m.ListObjectVersions(ctx, "b", opts)
		requireNoError(t, err)
		assertEqual(t, 1, len(versionItems(page)))

		got = append(got, versionItems(page)...)

		if !page.IsTruncated {
			break
		}

		opts.KeyMarker, opts.VersionIDMarker = page.NextKeyMarker, page.NextVersionIDMarker
	}

	if want := []string{"a@null", "p/", "q@null"}; !slices.Equal(got, want) {
		t.Errorf("paged %v, want %v", got, want)
	}

	none, err := m.ListObjectVersions(ctx, "b", driver.ListOptions{MaxKeysSet: true})
	requireNoError(t, err)
	assertEqual(t, 0, len(versionItems(none)))
	assertEqual(t, false, none.IsTruncated)

	_, err = m.ListObjectVersions(ctx, "b", driver.ListOptions{VersionIDMarker: "1"})
	assertError(t, err, true)
}

// Resuming after a deleted "null" version continues from its place in the
// version order, and only issued version IDs are accepted as markers.
func TestListObjectVersionsDeletedAndUnknownMarkers(t *testing.T) {
	m := newListingMock(t)
	ctx := context.Background()

	for _, enabled := range []bool{true, false, true} {
		requireNoError(t, m.SetBucketVersioning(ctx, "b", enabled))
		requireNoError(t, m.PutObject(ctx, "b", "k", []byte("x"), "text/plain", nil))
	}

	opts := driver.ListOptions{MaxKeys: 2}
	first, err := m.ListObjectVersions(ctx, "b", opts)
	requireNoError(t, err)
	assertEqual(t, nullVersionID, first.NextVersionIDMarker)

	all, err := m.ListObjectVersions(ctx, "b", driver.ListOptions{})
	requireNoError(t, err)

	want := []string{"k@" + all.Versions[2].VersionID}

	_, _, err = m.DeleteObjectVersion(ctx, "b", "k", nullVersionID)
	requireNoError(t, err)

	opts.KeyMarker, opts.VersionIDMarker = first.NextKeyMarker, first.NextVersionIDMarker
	next, err := m.ListObjectVersions(ctx, "b", opts)
	requireNoError(t, err)

	if got := versionItems(next); !slices.Equal(got, want) {
		t.Errorf("after deleted null = %v, want %v", got, want)
	}

	opts.VersionIDMarker = "garbage"
	_, err = m.ListObjectVersions(ctx, "b", opts)
	assertError(t, err, true)
}

// TestListingVersionsPages pages a version history whose keys mix objects put
// before versioning, versions, delete markers and keys with no version left.
func TestListingVersionsPages(t *testing.T) {
	ctx := context.Background()
	m := newListingMock(t, "a", "p/1", "z")
	requireNoError(t, m.SetVersioningStatus(ctx, "b", versioningEnabled))

	for _, k := range []string{"a", "k", "p/2", "gone"} {
		requireNoError(t, m.PutObject(ctx, "b", k, []byte("y"), "text/plain", nil))
	}

	requireNoError(t, m.DeleteObject(ctx, "b", "k"))

	gone, err := m.ListObjectVersions(ctx, "b", driver.ListOptions{Prefix: "gone"})
	requireNoError(t, err)

	_, _, err = m.DeleteObjectVersion(ctx, "b", "gone", gone.Versions[0].VersionID)
	requireNoError(t, err)

	want := []string{"a", "k", "k", "p/", "z"}

	for limit := 1; limit <= len(want)+1; limit++ {
		var got []string

		opts := driver.ListOptions{Delimiter: "/", MaxKeys: limit}

		for {
			page, err := m.ListObjectVersions(ctx, "b", opts)
			requireNoError(t, err)

			items := slices.Clone(page.CommonPrefixes)
			for i := range page.Versions {
				items = append(items, page.Versions[i].Key)
			}

			slices.Sort(items)

			got = append(got, items...)
			if len(items) > limit {
				t.Fatalf("a page of %d holds %v", limit, items)
			}

			if !page.IsTruncated {
				break
			}

			opts.KeyMarker, opts.VersionIDMarker = page.NextKeyMarker, page.NextVersionIDMarker
		}

		if !slices.Equal(got, want) {
			t.Errorf("pages of %d list %v, want %v", limit, got, want)
		}
	}
}
