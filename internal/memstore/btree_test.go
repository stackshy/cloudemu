package memstore

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"sort"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
)

// checkBTree verifies the B-tree invariants and returns the keys in order:
// sorted unique keys, every node but the root between btreeDegree-1 and
// maxNodeKeys keys, one more child than keys in an inner node, separators
// between their subtrees, and every leaf at the same depth.
func checkBTree(t *testing.T, tr *btree) []string {
	t.Helper()

	if tr.root == nil {
		return nil
	}

	var (
		out       []string
		leafDepth = -1
	)

	var walk func(n *bnode, depth int, lo, hi *string)

	walk = func(n *bnode, depth int, lo, hi *string) {
		require.LessOrEqual(t, len(n.keys), maxNodeKeys, "node too big")

		if n != tr.root {
			require.GreaterOrEqual(t, len(n.keys), btreeDegree-1, "node too small")
		}

		require.True(t, slices.IsSorted(n.keys) && len(slices.Compact(slices.Clone(n.keys))) == len(n.keys), "keys not sorted and unique")

		if len(n.keys) > 0 {
			first, last := n.keys[0], n.keys[len(n.keys)-1]
			require.True(t, (lo == nil || first > *lo) && (hi == nil || last < *hi), "keys outside their separators")
		}

		if n.leaf() {
			if leafDepth < 0 {
				leafDepth = depth
			}

			require.Equal(t, leafDepth, depth, "leaves at different depths")

			out = append(out, n.keys...)

			return
		}

		require.Len(t, n.children, len(n.keys)+1)

		for i, c := range n.children {
			clo, chi := lo, hi
			if i > 0 {
				clo = &n.keys[i-1]
			}

			if i < len(n.keys) {
				chi = &n.keys[i]
			}

			walk(c, depth+1, clo, chi)

			if i < len(n.keys) {
				out = append(out, n.keys[i])
			}
		}
	}

	walk(tr.root, 0, nil, nil)

	return out
}

func ascendAll(tr *btree, after string, strict bool) []string {
	var out []string

	tr.ascend(after, strict, func(k string) bool {
		out = append(out, k)

		return true
	})

	return out
}

func descendAll(tr *btree, before string, strict bool) []string {
	var out []string

	tr.descend(before, strict, func(k string) bool {
		out = append(out, k)

		return true
	})

	return out
}

// reversed returns a reversed copy of keys.
func reversed(keys []string) []string {
	out := slices.Clone(keys)
	slices.Reverse(out)

	return out
}

// TestBTreeInsertDeleteAscend drives the index through enough keys for a
// three-level tree, in random order, and checks it after every phase.
func TestBTreeInsertDeleteAscend(t *testing.T) {
	const n = 20000

	r := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // deterministic test data

	keys := make([]string, n)
	for i := range keys {
		keys[i] = fmt.Sprintf("key-%06d", i)
	}

	tr := &btree{}

	for _, i := range r.Perm(n) {
		tr.insert(keys[i])
	}

	tr.insert(keys[7])
	require.Equal(t, keys, checkBTree(t, tr), "a present key stays once")
	require.Equal(t, keys, ascendAll(tr, "", false))
	require.Equal(t, keys[101:], ascendAll(tr, keys[100], true))
	require.Equal(t, keys[101:], ascendAll(tr, keys[100]+"!", true), "after need not be a key")
	require.Empty(t, ascendAll(tr, keys[n-1], true))
	require.Equal(t, reversed(keys), descendAll(tr, "", false))
	require.Equal(t, reversed(keys[:100]), descendAll(tr, keys[100], true))
	require.Equal(t, reversed(keys[:101]), descendAll(tr, keys[100]+"!", true), "before need not be a key")
	require.Empty(t, descendAll(tr, keys[0], true))

	deleted := map[string]bool{}

	for _, i := range r.Perm(n)[:n*3/4] {
		tr.delete(keys[i])
		deleted[keys[i]] = true
	}

	tr.delete("missing")
	tr.delete(keys[slices.IndexFunc(keys, func(k string) bool { return deleted[k] })])

	want := slices.DeleteFunc(slices.Clone(keys), func(k string) bool { return deleted[k] })
	require.Equal(t, want, checkBTree(t, tr), "deleting an absent key changes nothing")
	require.Equal(t, want, ascendAll(tr, "", false))
	require.Equal(t, reversed(want), descendAll(tr, "", false))

	for _, k := range want {
		tr.delete(k)
	}

	require.Nil(t, tr.root, "an emptied tree has no root")
	require.Empty(t, ascendAll(tr, "", false))
}

// TestBTreeDeleteSeparators deletes keys held by inner nodes of trees built
// in ascending order, where split-off left nodes are minimal, so the delete
// takes the successor, the predecessor and the merge paths at every level.
func TestBTreeDeleteSeparators(t *testing.T) {
	empty := &btree{}
	empty.delete("a")
	require.Nil(t, empty.root, "deleting from an empty tree is a no-op")

	for _, n := range []int{maxNodeKeys + 1, 5000} {
		keys := make([]string, n)
		tr := &btree{}

		for i := range keys {
			keys[i] = fmt.Sprintf("key-%06d", i)
			tr.insert(keys[i])
		}

		left := map[string]bool{}
		for _, k := range keys {
			left[k] = true
		}

		for tr.root != nil && !tr.root.leaf() {
			for _, pick := range []int{len(tr.root.keys) - 1, 0} {
				k := tr.root.keys[pick]
				tr.delete(k)
				delete(left, k)
			}

			want := slices.DeleteFunc(slices.Clone(keys), func(k string) bool { return !left[k] })
			require.Equal(t, want, checkBTree(t, tr), "n=%d", n)
		}
	}
}

func TestBTreeAscendStops(t *testing.T) {
	tr := buildIndex(map[string]int{"a": 1, "b": 2, "c": 3, "": 0})

	var seen []string

	tr.ascend("", false, func(k string) bool {
		seen = append(seen, k)

		return k != "b"
	})

	require.Equal(t, []string{"", "a", "b"}, seen, "the empty key sorts first and fn stops the walk")
	require.Equal(t, []string{"a", "b", "c"}, ascendAll(tr, "", true), "strict starts after the empty key")

	seen = nil

	tr.descend("", false, func(k string) bool {
		seen = append(seen, k)

		return k != "b"
	})

	require.Equal(t, []string{"c", "b"}, seen, "a descent starts at the last key and fn stops it")
}

const maxFuzzOps = 8192

// fuzzKey maps a byte to one of a few hundred keys, so operations collide.
func fuzzKey(b byte) string { return "k" + strconv.Itoa(int(b)%200) }

// FuzzBTree interleaves the store's writers with ordered reads and checks
// that Page and RangeFrom always equal a sorted reference, and that the
// index keeps its invariants.
func FuzzBTree(f *testing.F) {
	f.Add([]byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9})
	f.Add([]byte{7, 0, 10, 0, 20, 1, 10, 7, 3, 30, 5, 9, 2, 40, 4, 50})
	f.Add(slices.Repeat([]byte{0, 3, 7, 1, 9, 2, 8, 6, 5, 4}, 60))

	seed := make([]byte, 4000)
	for i := range seed {
		seed[i] = byte(i*7 + i/3)
	}

	f.Add(seed)

	f.Fuzz(func(t *testing.T, ops []byte) {
		// Every eighth step checks the whole store, so long inputs only cost
		// time; a few thousand steps reach every tree shape the key space has.
		ops = ops[:min(len(ops), maxFuzzOps)]
		s := New[int]()
		ref := map[string]int{}

		for i := 0; i+1 < len(ops); i += 2 {
			fuzzStep(t, s, ref, ops[i], ops[i+1])
		}

		checkOrdered(t, s, ref, "", 0)
	})
}

func fuzzStep(t *testing.T, s *Store[int], ref map[string]int, op, arg byte) {
	t.Helper()

	k := fuzzKey(arg)

	switch op % 10 {
	case 0, 1:
		s.Set(k, int(arg))
		ref[k] = int(arg)
	case 2:
		require.Equal(t, hasKey(ref, k), s.Delete(k))
		delete(ref, k)
	case 3:
		require.Equal(t, hasKey(ref, k), s.UpdateOrDelete(k, func(v int) (int, bool) { return v, false }))
		delete(ref, k)
	case 4:
		if s.UpdateOrDelete(k, func(v int) (int, bool) { return v + 1, true }) {
			ref[k]++
		}
	case 5:
		require.Equal(t, !hasKey(ref, k), s.SetIfAbsent(k, int(arg)))

		if !hasKey(ref, k) {
			ref[k] = int(arg)
		}
	case 6:
		if arg%16 == 0 {
			s.Clear()
			clear(ref)
		}
	case 7:
		load := map[string]int{k: int(arg), fuzzKey(arg + 1): int(arg) + 1}
		data, err := json.Marshal(load)
		require.NoError(t, err)
		require.NoError(t, s.LoadSnapshot(data))

		for lk, lv := range load {
			ref[lk] = lv
		}
	default:
		checkOrdered(t, s, ref, fuzzKey(arg/2), int(arg%9))
	}
}

func hasKey(m map[string]int, k string) bool {
	_, ok := m[k]

	return ok
}

// checkOrdered compares a page, a full walk through the pages, a filtered
// page, RangeFrom and RangeBefore with the sorted reference, and the index
// with the reference keys.
func checkOrdered(t *testing.T, s *Store[int], ref map[string]int, after string, limit int) {
	t.Helper()

	keys := make([]string, 0, len(ref))
	for k := range ref {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	start := sort.Search(len(keys), func(i int) bool { return keys[i] > after })
	want := valuesOf(ref, keys[start:])

	got, next := s.Page(after, limit, nil)

	if limit > 0 && len(want) > limit {
		require.Equal(t, want[:limit], got)
		require.Equal(t, keys[start+limit-1], next)
	} else {
		require.Equal(t, want, nilIfEmpty(got))
		require.Empty(t, next)
	}

	require.Equal(t, valuesOf(ref, keys), walkPages(s, max(limit, 1)))

	odd := func(_ string, v int) bool { return v%2 == 1 }
	gotOdd, _ := s.Page("", 0, odd)
	wantOdd := slices.DeleteFunc(valuesOf(ref, keys), func(v int) bool { return v%2 == 0 })
	require.Equal(t, nilIfEmpty(wantOdd), nilIfEmpty(gotOdd))

	var ranged []string

	s.RangeFrom(after, limit%4, func(k string, v int) bool {
		require.Equal(t, ref[k], v)

		ranged = append(ranged, k)

		return true
	})

	require.Equal(t, nilIfEmpty(keys[start:]), nilIfEmpty(ranged))

	end := sort.SearchStrings(keys, after)
	if after == "" {
		end = len(keys)
	}

	var down []string

	s.RangeBefore(after, limit%4, func(k string, v int) bool {
		require.Equal(t, ref[k], v)

		down = append(down, k)

		return true
	})

	slices.Reverse(down)
	require.Equal(t, nilIfEmpty(keys[:end]), nilIfEmpty(down))

	s.mu.RLock()
	defer s.mu.RUnlock()

	if s.idx.keys != nil {
		require.Equal(t, nilIfEmpty(keys), nilIfEmpty(checkBTree(t, s.idx.keys)))
	}
}

func walkPages(s *Store[int], limit int) []int {
	var out []int

	after := ""

	for {
		items, next := s.Page(after, limit, nil)
		out = append(out, items...)

		if next == "" {
			return nilIfEmpty(out)
		}

		after = next
	}
}

func valuesOf(ref map[string]int, keys []string) []int {
	var out []int
	for _, k := range keys {
		out = append(out, ref[k])
	}

	return out
}

func nilIfEmpty[T any](s []T) []T {
	if len(s) == 0 {
		return nil
	}

	return s
}
