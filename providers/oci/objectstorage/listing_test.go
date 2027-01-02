package objectstorage

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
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

// TestVersionListingPages pages the versions of two names, starting at an
// object name, and deletes a version that was already listed between pages.
func TestVersionListingPages(t *testing.T) {
	tests := []struct {
		name   string
		start  string
		remove int // the version of k deleted after the first page, newest first; -1 for none
		want   []string
	}{
		{"from the start", "", -1, []string{"a", "k", "k", "k", "z"}},
		{"from a name", "k", -1, []string{"k", "k", "k", "z"}},
		{"no object of that name", "b", -1, []string{"k", "k", "k", "z"}},
		{"a listed version is deleted", "k", 0, []string{"k", "k", "k", "z"}},
		{"the last listed version is deleted", "k", 1, []string{"k", "k", "k", "z"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			m := New(config.NewOptions())

			require.NoError(t, m.CreateBucket(ctx, "b"))
			require.NoError(t, m.SetVersioningStatus(ctx, "b", VersioningEnabled))

			for _, k := range []string{"a", "k", "k", "k", "z"} {
				require.NoError(t, m.PutObject(ctx, "b", k, []byte("x"), "text/plain", nil))
			}

			var ids []string
			for _, v := range slices.Backward(chainOfBucket(t, m, "b", "k")) {
				ids = append(ids, v.versionID)
			}

			var got []string

			seen := map[string]bool{}
			opts := driver.ListOptions{PageToken: tc.start, MaxKeys: 2}

			for first := true; ; first = false {
				res, err := m.ListObjectVersions(ctx, "b", opts)
				require.NoError(t, err)
				require.LessOrEqual(t, len(res.Versions), 2)

				for i := range res.Versions {
					got = append(got, res.Versions[i].Key)
					seen[res.Versions[i].VersionID] = true
				}

				if !res.IsTruncated {
					break
				}

				if first && tc.remove >= 0 {
					_, _, err := m.DeleteObjectVersion(ctx, "b", "k", ids[tc.remove])
					require.NoError(t, err)
				}

				opts.KeyMarker, opts.VersionIDMarker = res.NextKeyMarker, res.NextVersionIDMarker
			}

			require.Equal(t, tc.want, got)
			require.Len(t, seen, len(tc.want), "a version was listed twice")
		})
	}
}

// TestVersionListingPrefixesPage counts common prefixes toward the page and
// does not repeat them on the next one.
func TestVersionListingPrefixesPage(t *testing.T) {
	ctx := t.Context()
	m := New(config.NewOptions())

	require.NoError(t, m.CreateBucket(ctx, "b"))

	for _, k := range []string{"d/1", "d/2", "e/1", "f"} {
		require.NoError(t, m.PutObject(ctx, "b", k, []byte("x"), "text/plain", nil))
	}

	opts := driver.ListOptions{Delimiter: "/", MaxKeys: 1}

	for _, want := range []string{"d/", "e/"} {
		res, err := m.ListObjectVersions(ctx, "b", opts)
		require.NoError(t, err)
		require.Equal(t, []string{want}, res.CommonPrefixes)
		require.Empty(t, res.Versions)
		require.True(t, res.IsTruncated)

		opts.KeyMarker, opts.VersionIDMarker = res.NextKeyMarker, res.NextVersionIDMarker
	}

	res, err := m.ListObjectVersions(ctx, "b", opts)
	require.NoError(t, err)
	require.Empty(t, res.CommonPrefixes)
	require.Len(t, res.Versions, 1)
	require.False(t, res.IsTruncated)

	opts.VersionIDMarker = "no-position"
	_, err = m.ListObjectVersions(ctx, "b", opts)
	require.True(t, cerrors.IsInvalidArgument(err), "a bad marker: %v", err)
}

func chainOfBucket(t *testing.T, m *Mock, bucket, name string) []*objectVersion {
	t.Helper()

	bkt, ok := m.buckets.Get(bucket)
	require.True(t, ok)

	return chainOf(bkt, name)
}

// TestListingDelimiter: OCI supports only '/' as a delimiter, so '-' is
// refused by both listings, while '/' and no delimiter work as before.
func TestListingDelimiter(t *testing.T) {
	ctx := t.Context()
	m := New(config.NewOptions())

	require.NoError(t, m.CreateBucket(ctx, "logs"))

	for _, k := range []string{"app-1.log", "app-2.log", "db-1.log", "dir/a.log"} {
		require.NoError(t, m.PutObject(ctx, "logs", k, []byte("x"), "text/plain", nil))
	}

	_, err := m.ListObjects(ctx, "logs", driver.ListOptions{Delimiter: "-"})
	require.True(t, cerrors.IsInvalidArgument(err), "%v", err)

	_, _, _, err = m.ListObjectDetails(ctx, "logs", driver.ListOptions{Delimiter: "-"})
	require.True(t, cerrors.IsInvalidArgument(err), "%v", err)

	_, err = m.ListObjectVersions(ctx, "logs", driver.ListOptions{Delimiter: "-"})
	require.True(t, cerrors.IsInvalidArgument(err), "%v", err)

	res, err := m.ListObjects(ctx, "logs", driver.ListOptions{Delimiter: "/"})
	require.NoError(t, err)
	require.Equal(t, []string{"dir/"}, res.CommonPrefixes)
	require.Len(t, res.Objects, 3)

	res, err = m.ListObjects(ctx, "logs", driver.ListOptions{})
	require.NoError(t, err)
	require.Empty(t, res.CommonPrefixes)
	require.Len(t, res.Objects, 4)

	versions, err := m.ListObjectVersions(ctx, "logs", driver.ListOptions{Delimiter: "/"})
	require.NoError(t, err)
	require.Equal(t, []string{"dir/"}, versions.CommonPrefixes)
}
