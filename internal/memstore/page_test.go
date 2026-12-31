package memstore

import (
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func lettered(keys ...string) *Store[string] {
	s := New[string]()
	for _, k := range keys {
		s.Set(k, "v-"+k)
	}

	return s
}

func TestPage(t *testing.T) {
	s := lettered("d", "b", "a", "e", "c")
	notC := func(k, _ string) bool { return k != "c" }

	tests := []struct {
		name      string
		after     string
		limit     int
		keep      func(string, string) bool
		wantItems []string
		wantNext  string
	}{
		{name: "first page", limit: 2, wantItems: []string{"v-a", "v-b"}, wantNext: "b"},
		{name: "middle page", after: "b", limit: 2, wantItems: []string{"v-c", "v-d"}, wantNext: "d"},
		{name: "last page is exact", after: "c", limit: 2, wantItems: []string{"v-d", "v-e"}},
		{name: "after past the end", after: "e", limit: 2},
		{name: "after need not be a key", after: "bb", limit: 1, wantItems: []string{"v-c"}, wantNext: "c"},
		{name: "no limit returns every match", after: "a", wantItems: []string{"v-b", "v-c", "v-d", "v-e"}},
		{name: "keep skips without using the limit", limit: 2, after: "b", keep: notC, wantItems: []string{"v-d", "v-e"}},
		{name: "next only when more match", limit: 3, after: "a", keep: notC, wantItems: []string{"v-b", "v-d", "v-e"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			items, next := s.Page(tc.after, tc.limit, tc.keep)
			assert.Equal(t, tc.wantItems, items)
			assert.Equal(t, tc.wantNext, next)
		})
	}
}

func TestPageIndexLifecycle(t *testing.T) {
	s := lettered("b", "a")

	require.Nil(t, s.idx.keys, "no index before the first ordered read")

	items, _ := s.Page("", 0, nil)
	require.Equal(t, []string{"v-a", "v-b"}, items)
	require.NotNil(t, s.idx.keys, "the first ordered read builds the index")

	s.Set("c", "v-c")
	require.True(t, s.SetIfAbsent("0", "v-0"))
	require.True(t, s.Delete("a"))
	require.True(t, s.UpdateOrDelete("b", func(v string) (string, bool) { return v, false }))
	require.True(t, s.Update("c", func(string) string { return "v-c2" }))

	items, _ = s.Page("", 0, nil)
	require.Equal(t, []string{"v-0", "v-c2"}, items, "writers keep the index in step")

	s.Set("d", "v-d")

	_, err := s.DeleteWhere(func(k, _ string) (bool, error) { return k == "d", nil })
	require.NoError(t, err)

	items, _ = s.Page("", 0, nil)
	require.Equal(t, []string{"v-0", "v-c2"}, items, "DeleteWhere keeps the index in step")

	require.NoError(t, s.LoadSnapshot([]byte(`{"z":"v-z","a":"v-a"}`)))
	require.Nil(t, s.idx.keys, "LoadSnapshot drops the index")

	items, _ = s.Page("", 0, nil)
	require.Equal(t, []string{"v-0", "v-a", "v-c2", "v-z"}, items, "the next ordered read rebuilds it")

	s.Clear()
	require.Nil(t, s.idx.keys, "Clear drops the index")

	items, next := s.Page("", 1, nil)
	require.Empty(t, items)
	require.Empty(t, next)
}

func TestRangeFrom(t *testing.T) {
	s := lettered("c", "a", "e", "b", "d")

	collect := func(after string, chunk int) []string {
		var out []string

		s.RangeFrom(after, chunk, func(k, v string) bool {
			assert.Equal(t, "v-"+k, v)

			out = append(out, k)

			return true
		})

		return out
	}

	for _, chunk := range []int{-1, 0, 1, 2, 5, 6, 100} {
		assert.Equal(t, []string{"a", "b", "c", "d", "e"}, collect("", chunk), "chunk %d", chunk)
		assert.Equal(t, []string{"d", "e"}, collect("c", chunk), "chunk %d", chunk)
		assert.Empty(t, collect("e", chunk), "chunk %d", chunk)
	}
}

func TestRangeViewBefore(t *testing.T) {
	s := lettered("c", "a", "e", "b", "d")
	s.AddView("keys", func(k, _ string) (string, bool) { return k, true })

	collect := func(before string, chunk int) []string {
		var out []string

		s.RangeViewBefore("keys", before, chunk, func(k, v string) bool {
			assert.Equal(t, "v-"+k, v)

			out = append(out, k)

			return true
		})

		return out
	}

	for _, chunk := range []int{-1, 0, 1, 2, 5, 6, 100} {
		assert.Equal(t, []string{"e", "d", "c", "b", "a"}, collect("", chunk), "chunk %d", chunk)
		assert.Equal(t, []string{"b", "a"}, collect("c", chunk), "chunk %d", chunk)
		assert.Equal(t, []string{"c", "b", "a"}, collect("c!", chunk), "chunk %d", chunk)
		assert.Empty(t, collect("a", chunk), "chunk %d", chunk)
	}
}

// numbered returns a store with keys k000..k<n-1>.
func numbered(n int) *Store[int] {
	s := New[int]()
	for i := range n {
		s.Set(fmt.Sprintf("k%03d", i), i)
	}

	return s
}

// TestRangeFromEarlyStop proves the range reads one chunk at a time: fn
// stops the range at once, keys that fn deletes beyond the chunk in hand
// are never delivered (so they were not read ahead), and a key fn adds after
// the chunk is.
func TestRangeFromEarlyStop(t *testing.T) {
	const chunk = 10

	t.Run("stop", func(t *testing.T) {
		s := numbered(100)
		calls := 0

		s.RangeFrom("", chunk, func(string, int) bool {
			calls++

			return calls < 15
		})

		assert.Equal(t, 15, calls, "fn returning false ends the range")
	})

	t.Run("reads one chunk ahead at most", func(t *testing.T) {
		s := numbered(100)

		var got []string

		s.RangeFrom("", chunk, func(k string, _ int) bool {
			if k == "k000" {
				for i := chunk; i < 100; i++ {
					s.Delete(fmt.Sprintf("k%03d", i))
				}

				s.Set("k0095", 95) // sorts right after k009
			}

			got = append(got, k)

			return true
		})

		want := []string{"k000", "k001", "k002", "k003", "k004", "k005", "k006", "k007", "k008", "k009", "k0095"}
		assert.Equal(t, want, got)
	})
}

// TestPageConcurrent runs pages and ranges against writers under -race:
// every page and every range is in strict key order.
func TestPageConcurrent(t *testing.T) {
	s := New[string]()
	for i := range 300 {
		k := fmt.Sprintf("k%03d", i)
		s.Set(k, k)
	}

	var wg sync.WaitGroup

	for w := range 4 {
		wg.Go(func() {
			for i := range 2000 {
				k := fmt.Sprintf("k%03d", (i*7+w*31)%400)
				if i%3 == 0 {
					s.Delete(k)
				} else {
					s.Set(k, k)
				}
			}
		})
	}

	for range 3 {
		wg.Go(func() {
			for range 200 {
				var keys []string

				after := ""

				for {
					items, next := s.Page(after, 17, nil)
					keys = append(keys, items...)

					if next == "" {
						break
					}

					after = next
				}

				assert.True(t, slices.IsSorted(keys) && len(slices.Compact(slices.Clone(keys))) == len(keys), "pages in key order")
			}
		})

		wg.Go(func() {
			for range 200 {
				var keys []string

				s.RangeFrom("", 13, func(k, _ string) bool {
					keys = append(keys, k)

					return true
				})

				assert.True(t, slices.IsSorted(keys) && len(slices.Compact(slices.Clone(keys))) == len(keys), "range in key order")
			}
		})
	}

	wg.Wait()

	s.mu.RLock()
	defer s.mu.RUnlock()

	keys := checkBTree(t, s.idx.keys)
	assert.Len(t, keys, len(s.items), "the index holds every key after the writers stop")
}
