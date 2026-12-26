package memstore

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

// byRank orders "<rank>/<name>" values by rank and leaves out those without
// one.
func byRank(key, v string) (string, bool) {
	rank, _, ok := strings.Cut(v, "/")

	return rank + "/" + key, ok
}

// viewEntries lists a view forward and checks that backward is its reverse.
func viewEntries(t *testing.T, s *Store[string], name string) []string {
	t.Helper()

	var up, down []string

	s.RangeViewFrom(name, "", 2, func(e, _ string) bool { up = append(up, e); return true })
	s.RangeViewBefore(name, "", 2, func(e, _ string) bool { down = append(down, e); return true })
	slices.Reverse(down)
	require.Equal(t, up, down)

	return up
}

// TestViewFollowsEveryWrite runs every way to write a store and checks the
// view after each.
func TestViewFollowsEveryWrite(t *testing.T) {
	s := New[string]()
	s.Set("a", "3/x")
	s.Set("b", "1/x")
	s.AddView("rank", byRank)

	steps := []struct {
		name string
		do   func()
		want []string
	}{
		{"filled", func() {}, []string{"1/b", "3/a"}},
		{"set new", func() { s.Set("c", "2/x") }, []string{"1/b", "2/c", "3/a"}},
		{"set moves", func() { s.Set("b", "4/x") }, []string{"2/c", "3/a", "4/b"}},
		{"set same place", func() { s.Set("b", "4/y") }, []string{"2/c", "3/a", "4/b"}},
		{"set leaves the view", func() { s.Set("c", "none") }, []string{"3/a", "4/b"}},
		{"set if absent", func() { s.SetIfAbsent("d", "5/x"); s.SetIfAbsent("a", "9/x") }, []string{"3/a", "4/b", "5/d"}},
		{"update", func() { s.Update("a", func(string) string { return "6/x" }) }, []string{"4/b", "5/d", "6/a"}},
		{"mutate", func() { _, _ = s.Mutate("a", func(v *string) error { *v = "1/x"; return nil }) }, []string{"1/a", "4/b", "5/d"}},
		{"failed mutate", func() {
			_, _ = s.Mutate("a", func(v *string) error { *v = "8/x"; return fmt.Errorf("no") })
		}, []string{"1/a", "4/b", "5/d"}},
		{"update or delete keeps", func() {
			s.UpdateOrDelete("d", func(string) (string, bool) { return "0/x", true })
		}, []string{"0/d", "1/a", "4/b"}},
		{"update or delete drops", func() { s.UpdateOrDelete("d", func(v string) (string, bool) { return v, false }) }, []string{"1/a", "4/b"}},
		{"delete", func() { s.Delete("a"); s.Delete("c") }, []string{"4/b"}},
		{"load", func() { require.NoError(t, s.LoadSnapshot([]byte(`{"e":"2/x","b":"7/x"}`))) }, []string{"2/e", "7/b"}},
		{"clear", s.Clear, nil},
		{"after clear", func() { s.Set("z", "1/x") }, []string{"1/z"}},
	}

	for _, st := range steps {
		st.do()
		require.Equal(t, st.want, viewEntries(t, s, "rank"), st.name)
	}

	if !s.HasView("rank") || s.HasView("other") {
		t.Error("HasView does not match the views added")
	}

	s.DropView("rank")

	if s.HasView("rank") {
		t.Error("HasView finds a dropped view")
	}
	require.Empty(t, viewEntries(t, s, "rank"))
	s.Set("y", "1/x")
}

func TestViewRangeStartsAndStops(t *testing.T) {
	s := New[string]()
	s.AddView("rank", byRank)

	for i := range 10 {
		s.Set(fmt.Sprint("k", i), fmt.Sprintf("%d/x", 9-i))
	}

	var got []string

	take := func(n int) func(e, v string) bool {
		got = nil

		return func(e, v string) bool {
			require.Equal(t, v[:1], e[:1], "the value of the entry")

			got = append(got, e)

			return len(got) < n
		}
	}

	// A start need not exist, and is left out when it does.
	s.RangeViewFrom("rank", "3/k6", 2, take(3))
	require.Equal(t, []string{"4/k5", "5/k4", "6/k3"}, got)

	s.RangeViewBefore("rank", "3/a", 2, take(2))
	require.Equal(t, []string{"2/k7", "1/k8"}, got)
}

// TestViewConcurrentWrites writes from several goroutines while others read,
// then checks that the view holds one current entry per value.
func TestViewConcurrentWrites(t *testing.T) {
	s := New[string]()
	s.AddView("rank", byRank)

	var wg sync.WaitGroup

	for w := range 4 {
		wg.Go(func() {
			for i := range 500 {
				key := fmt.Sprint("k", i%20)
				if i%5 == w {
					s.Delete(key)

					continue
				}

				s.Set(key, fmt.Sprintf("%d/x", (i+w)%7))
			}
		})
		wg.Go(func() {
			for range 200 {
				last := ""
				s.RangeViewFrom("rank", "", 3, func(e, _ string) bool {
					if e <= last {
						t.Errorf("entry %q after %q", e, last)
					}

					last = e

					return true
				})
			}
		})
	}

	wg.Wait()

	want := make([]string, 0, s.Len())
	for k, v := range maps.All(s.All()) {
		e, _ := byRank(k, v)
		want = append(want, e)
	}

	slices.Sort(want)
	require.Equal(t, want, viewEntries(t, s, "rank"))
}
