package gcs

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"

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

func TestCompileGlob(t *testing.T) {
	for _, tc := range []struct {
		pattern   string
		match, no []string
	}{
		{"foo*bar", []string{"foobar", "foo-bar"}, []string{"foo/bar", "xfoobar", "foobarx"}},
		{"foo?bar", []string{"foo-bar", "fooébar"}, []string{"foobar", "foo/bar"}},
		{"foo**bar", []string{"foobar", "foo/a/bar"}, []string{"foo/ba"}},
		{"foo/**/bar", []string{"foo/bar", "foo/baz/bar", "foo/a/b/bar"}, []string{"foobar", "foo/xbar"}},
		{"**/bar", []string{"bar", "a/bar"}, []string{"xbar"}},
		{"foo**/bar", []string{"foo/bar", "fooa/b/bar"}, []string{"foobar"}},
		{"**/", []string{"a/", "a/b/"}, []string{"a", "a/b"}},
		{"**?", []string{"a", "a/b"}, []string{"a/"}},
		{"foo/bar/*?", []string{"foo/bar/dog.jpeg"}, []string{"foo/bar/", "foo/bar/a/b"}},
		{"[abc].txt", []string{"a.txt"}, []string{"d.txt", "ab.txt", "axtxt"}},
		{"[0-9XYZa-z]", []string{"5", "Y", "q"}, []string{"A", "-"}},
		{"[!0-9XYZa-z]", []string{"A"}, []string{"5", "Y", "q"}},
		{"[^abc]", []string{"d", "^"}, []string{"a"}},
		{`[a\-c]`, []string{"a", "-", "c"}, []string{"b"}},
		{`[\]\\]`, []string{"]", `\`}, []string{"["}},
		{"[a-]", []string{"a", "-"}, []string{"b"}},
		{"{foo,{a,b}{x,y},bar}", []string{"foo", "ax", "by", "bar"}, []string{"a", "foobar"}},
		{"{foo*,*bar}", []string{"foox", "xbar"}, []string{"xfoo", "foo/x"}},
		{`\?\*\[\{a,b\}`, []string{"?*[{a,b}"}, []string{"xx[{a,b}"}},
		{"a.b+(c)|d$", []string{"a.b+(c)|d$"}, []string{"axb+(c)|d$"}},
		{"a*", []string{"a\nb"}, nil},
	} {
		re, err := compileGlob(tc.pattern)
		require.NoError(t, err, tc.pattern)

		for _, name := range tc.match {
			assert.True(t, re.MatchString(name), "%s must match %q", tc.pattern, name)
		}

		for _, name := range tc.no {
			assert.False(t, re.MatchString(name), "%s must not match %q", tc.pattern, name)
		}
	}

	for _, pattern := range []string{"{a/b,c}", `{a\/b}`, "{a**}", "{a", "[a", "[!", "[z-a]", `a\`} {
		_, err := compileGlob(pattern)
		assert.True(t, cerrors.IsInvalidArgument(err), "%s: got %v", pattern, err)
	}
}

func TestFilteredListingResumesAtTrailingDelimiter(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()
	require.NoError(t, m.CreateBucket(ctx, "filtered"))

	for _, key := range []string{"a/", "a/b/", "a/b/c", "d"} {
		require.NoError(t, m.PutObject(ctx, "filtered", key, nil, "", nil))
	}

	for _, list := range []func(context.Context, string, driver.ListOptions) (*driver.ListResult, error){
		m.ListObjects, m.ListObjectGenerations,
	} {
		opts := driver.ListOptions{Delimiter: "/", MatchGlob: "**", IncludeTrailingDelimiter: true, MaxKeys: 1}
		var got []string
		for {
			page, err := list(ctx, "filtered", opts)
			require.NoError(t, err)
			require.Equal(t, 1, len(page.Objects)+len(page.CommonPrefixes))
			if len(page.Objects) != 0 {
				got = append(got, page.Objects[0].Key)
			} else {
				got = append(got, "prefix "+page.CommonPrefixes[0])
			}
			if opts.PageToken = page.NextPageToken; opts.PageToken == "" {
				break
			}
			require.Less(t, len(got), 6, "page token did not advance")
		}
		assert.Equal(t, []string{"prefix a/", "a/", "prefix a/b/", "a/b/", "a/b/c", "d"}, got)
	}
}

// TestGlobListingKeepsNameEqualToPrefix: a delimiter inside the prefix does not
// hide an object, with or without matchGlob.
func TestGlobListingKeepsNameEqualToPrefix(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()
	require.NoError(t, m.CreateBucket(ctx, "filtered"))
	require.NoError(t, m.PutObject(ctx, "filtered", "dir/", nil, "", nil))

	for _, glob := range []string{"", "**"} {
		res, err := m.ListObjects(ctx, "filtered", driver.ListOptions{Prefix: "dir/", Delimiter: "/", MatchGlob: glob})
		require.NoError(t, err)
		require.Len(t, res.Objects, 1, "glob %q", glob)
		assert.Equal(t, "dir/", res.Objects[0].Key)
		assert.Empty(t, res.CommonPrefixes)
	}
}

// TestGlobSlashInBracketInsideBraces: a bracket expression cannot bring '/'
// into a brace expansion, and outside braces it still matches it.
func TestGlobSlashInBracketInsideBraces(t *testing.T) {
	m, _ := newClockMock(t)
	ctx := context.Background()
	_, err := m.PutObjectGCS(ctx, "bkt", "a/b", []byte("x"), "", nil, nil, driver.GCSPrecondition{})
	require.NoError(t, err)

	for _, glob := range []string{"{a[/]b,c}", `{a[\/]b,c}`, "{a[x/]b,c}"} {
		_, err := m.ListObjects(ctx, "bkt", driver.ListOptions{MatchGlob: glob})
		assert.True(t, cerrors.IsInvalidArgument(err), "%s: got %v", glob, err)
	}

	for _, glob := range []string{"a[/]b", "a[/]{b,c}"} {
		res, err := m.ListObjects(ctx, "bkt", driver.ListOptions{MatchGlob: glob})
		require.NoError(t, err, glob)
		assert.Len(t, res.Objects, 1, glob)
	}
}
