package pagination

import (
	"encoding/base64"
	"fmt"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
)

func TestEncodeDecodeKey(t *testing.T) {
	tests := []struct {
		name string
		key  string
	}{
		{name: "simple", key: "bucket-a"},
		{name: "object path", key: "photos/2026/12/25/img 01.png"},
		{name: "unicode", key: "dossier/été/ß"},
		{name: "token-like", key: "k:k:"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			token := EncodeKey(tc.key)
			require.NotEmpty(t, token)
			assert.Equal(t, base64.RawURLEncoding.EncodeToString([]byte(keyPrefix+tc.key)), token, "URL-safe, no padding")

			got, err := DecodeKey(token)
			require.NoError(t, err)
			assert.Equal(t, tc.key, got)
		})
	}

	assert.Empty(t, EncodeKey(""), "no position is no token")

	got, err := DecodeKey("")
	require.NoError(t, err)
	assert.Empty(t, got, "no token starts at the first key")
}

func TestDecodeKeyBadToken(t *testing.T) {
	tests := []struct {
		name  string
		token string
	}{
		{name: "not base64", token: "!!!"},
		{name: "padded standard base64", token: base64.StdEncoding.EncodeToString([]byte("k:ab"))},
		{name: "an offset token", token: EncodeToken(10)},
		{name: "no prefix", token: base64.RawURLEncoding.EncodeToString([]byte("bucket-a"))},
		{name: "prefix only", token: base64.RawURLEncoding.EncodeToString([]byte("k:"))},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := DecodeKey(tc.token)
			require.Error(t, err)
			assert.True(t, cerrors.IsInvalidArgument(err), "a bad token is InvalidArgument, got %v", err)
			assert.Empty(t, got)
		})
	}
}

// countingStore counts the entries a page visits.
type countingStore struct {
	*memstore.Store[int]
	visited int
}

func (c *countingStore) RangeFrom(after string, chunk int, fn func(key string, v int) bool) {
	c.Store.RangeFrom(after, chunk, func(k string, v int) bool {
		c.visited++

		return fn(k, v)
	})
}

func newCountingStore(keys ...string) *countingStore {
	s := memstore.New[int]()
	for i, k := range keys {
		s.Set(k, i)
	}

	return &countingStore{Store: s}
}

func collectStorePages(t *testing.T, s Ranger[int], prefix string, limit int, keep func(string, int) bool) []int {
	t.Helper()

	var (
		out   []int
		token string
	)

	for range 100 {
		page, next, err := StorePage(s, prefix, token, limit, keep)
		require.NoError(t, err)

		out = append(out, page...)

		if next == "" {
			return out
		}

		token = next
	}

	t.Fatal("paging did not end")

	return nil
}

func TestStorePage(t *testing.T) {
	keys := []string{"a/1", "a/2", "a/3", "b/1", "b/2", "c/1"}

	tests := []struct {
		name   string
		prefix string
		limit  int
		keep   func(string, int) bool
		want   []int
	}{
		{name: "whole store", limit: 2, want: []int{0, 1, 2, 3, 4, 5}},
		{name: "one parent", prefix: "b/", limit: 1, want: []int{3, 4}},
		{name: "keep filters", limit: 2, keep: func(_ string, v int) bool { return v%2 == 0 }, want: []int{0, 2, 4}},
		{name: "no limit is every match", prefix: "a/", want: []int{0, 1, 2}},
		{name: "empty parent", prefix: "z/", limit: 2},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, collectStorePages(t, newCountingStore(keys...), tc.prefix, tc.limit, tc.keep))
		})
	}
}

func TestStorePageStopsAtThePrefix(t *testing.T) {
	keys := make([]string, 0, 1000)
	for i := range 1000 {
		keys = append(keys, fmt.Sprintf("p%03d/c", i))
	}

	s := newCountingStore(keys...)

	page, next, err := StorePage(Ranger[int](s), "p500/", "", 10, nil)
	require.NoError(t, err)
	assert.Equal(t, []int{500}, page)
	assert.Empty(t, next)
	assert.LessOrEqual(t, s.visited, 2, "a parent's page reads its keys and the first key past them")

	s.visited = 0
	page, next, err = StorePage(Ranger[int](s), "", EncodeKey("p899/c"), 3, nil)
	require.NoError(t, err)
	assert.Equal(t, []int{900, 901, 902}, page)
	assert.Equal(t, EncodeKey("p902/c"), next)
	assert.LessOrEqual(t, s.visited, 4, "a page seeks to its token and reads one entry past the page")
}

func TestStorePageKeepsPlaceWhenTheStoreChanges(t *testing.T) {
	s := newCountingStore("k1", "k2", "k3", "k4", "k5")

	page, next, err := StorePage(Ranger[int](s), "", "", 2, nil)
	require.NoError(t, err)
	assert.Equal(t, []int{0, 1}, page)

	s.Delete("k1")
	s.Set("k0", 9)

	page, _, err = StorePage(Ranger[int](s), "", next, 2, nil)
	require.NoError(t, err)
	assert.Equal(t, []int{2, 3}, page, "the next page starts after k2, not at an offset")
}

func TestStorePageBadToken(t *testing.T) {
	_, _, err := StorePage(Ranger[int](newCountingStore("a")), "", EncodeToken(1), 1, nil)
	assert.True(t, cerrors.IsInvalidArgument(err), "an offset token is not a key token: %v", err)
}

type sortedItem struct {
	name string
	at   int
}

func itemPos(it sortedItem) []string { return []string{fmt.Sprintf("%05d", it.at), it.name} }

func TestSortedPage(t *testing.T) {
	items := func() []sortedItem {
		return []sortedItem{{"e", 3}, {"a", 5}, {"c", 1}, {"b", 5}, {"d", 2}}
	}

	tests := []struct {
		name  string
		cmp   func(a, b []string) int
		limit int
		want  string
	}{
		{name: "ascending", cmp: Ascending, limit: 2, want: "cdeab"},
		{name: "descending", cmp: Descending, limit: 2, want: "baedc"},
		{name: "no limit", cmp: Ascending, want: "cdeab"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var (
				got   string
				token string
			)

			for range 10 {
				page, next, err := SortedPage(items(), itemPos, tc.cmp, token, tc.limit)
				require.NoError(t, err)

				for _, it := range page {
					got += it.name
				}

				if next == "" {
					break
				}

				token = next
			}

			assert.Equal(t, tc.want, got)
		})
	}
}

func TestSortedPageKeepsPlaceWhenItemsChange(t *testing.T) {
	list := []sortedItem{{"a", 1}, {"b", 2}, {"c", 3}, {"d", 4}}

	page, next, err := SortedPage(list, itemPos, Ascending, "", 2)
	require.NoError(t, err)
	assert.Equal(t, []sortedItem{{"a", 1}, {"b", 2}}, page)

	// b, the last item of the page, is gone and an item sorts before it.
	changed := []sortedItem{{"a", 1}, {"z", 0}, {"c", 3}, {"d", 4}}

	page, next, err = SortedPage(changed, itemPos, Ascending, next, 2)
	require.NoError(t, err)
	assert.Equal(t, []sortedItem{{"c", 3}, {"d", 4}}, page)
	assert.Empty(t, next)
}

func TestSortedPageBadToken(t *testing.T) {
	for name, token := range map[string]string{
		"offset token":   EncodeToken(1),
		"not a position": EncodeKey("plain"),
		"empty position": EncodeKey("[]"),
	} {
		_, _, err := SortedPage([]sortedItem{{"a", 1}}, itemPos, Ascending, token, 1)
		assert.True(t, cerrors.IsInvalidArgument(err), "%s: %v", name, err)
	}
}

func TestIntPositionSortsAsTheNumber(t *testing.T) {
	nums := []int64{math.MinInt64, -1 << 40, -2, -1, 0, 1, 9, 10, 1 << 40, math.MaxInt64}

	for i := 1; i < len(nums); i++ {
		assert.Less(t, IntPosition(nums[i-1]), IntPosition(nums[i]), "%d < %d", nums[i-1], nums[i])
	}
}

func TestKeyedPage(t *testing.T) {
	items := make([]sortedItem, 0, 150)
	for i := range 150 {
		items = append(items, sortedItem{name: "x", at: 149 - i})
	}

	page, err := KeyedPage(items, itemPos, Ascending, "", 0)
	require.NoError(t, err)
	assert.Len(t, page.Items, 100, "no size is the default page")
	assert.Equal(t, 0, page.Items[0].at)
	assert.True(t, page.HasMore)

	page, err = KeyedPage(items, itemPos, Ascending, page.NextPageToken, 100)
	require.NoError(t, err)
	assert.Len(t, page.Items, 50)
	assert.Equal(t, 100, page.Items[0].at)
	assert.False(t, page.HasMore)
	assert.Empty(t, page.NextPageToken)

	_, err = KeyedPage(items, itemPos, Ascending, EncodeToken(1), 1)
	assert.True(t, cerrors.IsInvalidArgument(err), "%v", err)
}

func TestParseSize(t *testing.T) {
	for raw, want := range map[string]int{"": 0, "0": 0, "25": 25} {
		n, err := ParseSize(raw)
		if err != nil || n != want {
			t.Errorf("ParseSize(%q) = %d, %v, want %d", raw, n, err, want)
		}
	}

	for _, raw := range []string{"-1", "abc", "1.5", "99999999999"} {
		if _, err := ParseSize(raw); !cerrors.IsInvalidArgument(err) {
			t.Errorf("ParseSize(%q): %v, want InvalidArgument", raw, err)
		}
	}
}
