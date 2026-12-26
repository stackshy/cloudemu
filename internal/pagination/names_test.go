package pagination

import (
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
)

func nameStore(names ...string) *memstore.Store[string] {
	s := memstore.New[string]()
	for _, n := range names {
		s.Set(n, "v:"+n)
	}

	return s
}

// walked lists a selection as "name" or, for a common prefix, "prefix<key".
func walked[V any](s Ranger[V], sel Names) []string {
	out := []string{}

	WalkNames(s, sel, func(n Name[V]) bool {
		item := n.Key
		if n.CommonPrefix != "" {
			item = n.CommonPrefix + "<" + n.Key
		}

		out = append(out, item)

		return true
	})

	return out
}

func TestWalkNames(t *testing.T) {
	s := nameStore("a", "d/", "d/1", "d/2", "d/x/1", "d0", "e/1", "z")

	tests := []struct {
		name string
		sel  Names
		want []string
	}{
		{"all", Names{}, []string{"a", "d/", "d/1", "d/2", "d/x/1", "d0", "e/1", "z"}},
		{"a name equal to the prefix", Names{Prefix: "d/"}, []string{"d/", "d/1", "d/2", "d/x/1"}},
		{"delimiter", Names{Delimiter: "/"}, []string{"a", "d/<d/", "d0", "e/<e/1", "z"}},
		{"prefix and delimiter", Names{Prefix: "d/", Delimiter: "/"}, []string{"d/", "d/1", "d/2", "d/x/<d/x/1"}},
		{"after a name", Names{After: "d/1"}, []string{"d/2", "d/x/1", "d0", "e/1", "z"}},
		{"after a common prefix", Names{Delimiter: "/", After: "d/"}, []string{"d0", "e/<e/1", "z"}},
		{"after a name in a group", Names{Delimiter: "/", After: "d/1"}, []string{"d0", "e/<e/1", "z"}},
		{"after a name before the prefix", Names{Prefix: "e", After: "a"}, []string{"e/1"}},
		{"from a name", Names{From: "d/2"}, []string{"d/2", "d/x/1", "d0", "e/1", "z"}},
		{"from a name in a group", Names{Delimiter: "/", From: "d/2"}, []string{"d/<d/2", "d0", "e/<e/1", "z"}},
		{"from no name", Names{From: "d00"}, []string{"e/1", "z"}},
		{"past the prefix", Names{Prefix: "d/", From: "e"}, []string{}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { assert.Equal(t, tc.want, walked(s, tc.sel)) })
	}
}

func TestPageNames(t *testing.T) {
	s := nameStore("a", "d/1", "d/2", "e")
	sel := Names{Delimiter: "/"}

	p := PageNames(s, sel, 2)
	assert.Equal(t, NamePage[string]{Items: []string{"v:a"}, Prefixes: []string{"d/"}, Last: "d/", Next: "e"}, p)

	assert.Equal(t, NamePage[string]{Items: []string{"v:e"}, Last: "e"}, PageNames(s, Names{Delimiter: "/", After: p.Last}, 2))
	assert.Equal(t, NamePage[string]{Items: []string{"v:e"}, Last: "e"}, PageNames(s, Names{Delimiter: "/", From: p.Next}, 2))
	assert.Empty(t, PageNames(s, sel, 3).Next, "a full last page has no next one")
	assert.Equal(t, NamePage[string]{}, PageNames(s, sel, 0))
}

// TestWalkNamesRandom compares walks over random byte strings, UTF-8 or not,
// with a scan of the sorted names.
func TestWalkNamesRandom(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // a repeatable sequence
	word := func(n int) string {
		b := make([]byte, r.IntN(n))
		for i := range b {
			b[i] = "\x00ab/\xfe\xff"[r.IntN(6)]
		}

		return string(b)
	}

	for range 2000 {
		a, b := memstore.New[string](), memstore.New[int]()

		var names []string

		for range r.IntN(60) {
			n := "/" + word(6)
			names = append(names, n)

			if r.IntN(2) == 0 {
				a.Set(n, "")
			} else {
				b.Set(n, 0)
			}
		}

		slices.Sort(names)

		sel := Names{Prefix: word(3), Delimiter: []string{"", "/", "a/"}[r.IntN(3)]}
		if r.IntN(2) == 0 {
			sel.After = word(5)
		} else {
			sel.From = word(5)
		}

		want := scanNames(slices.Compact(names), sel)
		assert.Equal(t, want, walked(MergedKeys[string, int]{A: a, B: b}, sel), "%+q %+q", names, sel)
	}
}

func scanNames(names []string, sel Names) []string {
	out, last := []string{}, ""

	for _, n := range names {
		if !strings.HasPrefix(n, sel.Prefix) || n < sel.From || n <= sel.After {
			continue
		}

		common := ""
		if sel.Delimiter != "" {
			if head, _, ok := strings.Cut(n[len(sel.Prefix):], sel.Delimiter); ok {
				common = sel.Prefix + head + sel.Delimiter
			}
		}

		switch {
		case common == "":
			out = append(out, n)
		case common != last && common > sel.After:
			out = append(out, common+"<"+n)
			last = common
		}
	}

	return out
}

func TestMergedKeysChunks(t *testing.T) {
	a, b := memstore.New[string](), memstore.New[int]()

	var want []string

	for c := 'a'; c <= 'z'; c++ {
		want = append(want, string(c))

		if c%3 != 0 {
			a.Set(string(c), "")
		}

		if c%3 != 1 {
			b.Set(string(c), 0)
		}
	}

	for chunk := range 30 {
		var got []string

		MergedKeys[string, int]{A: a, B: b}.RangeFrom("", chunk, func(k string, _ struct{}) bool {
			got = append(got, k)

			return true
		})

		assert.Equal(t, want, got, "chunk %d", chunk)
	}
}
