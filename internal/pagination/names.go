package pagination

import (
	"slices"
	"strings"
)

const (
	// maxNameChunk is the most entries a name walk reads at once.
	maxNameChunk = 128

	// chunkGrowth is how much larger each following read is.
	chunkGrowth = 2

	// maxByte is a byte no UTF-8 name holds.
	maxByte = "\xff"
)

// Names selects the names of an object listing: those that start with
// Prefix, sort after After and are not before From. With a Delimiter, the
// names that hold it after the prefix are rolled up into common prefixes, and
// a common prefix that does not sort after After is left out.
type Names struct {
	Prefix, Delimiter string
	After             string // the last name or common prefix of the previous page
	From              string // the first name of this page
}

// Name is one item of an object listing: a name with its value or, when
// CommonPrefix is set, the names rolled up into it, of which Key is the first
// in the listing.
type Name[V any] struct {
	Key          string
	CommonPrefix string
	Value        V
}

// WalkNames calls fn for each item of the listing in name order until fn
// returns false. It seeks to the first name and past the names of each common
// prefix and stops at the end of the prefix, so it reads the items it hands
// out, one entry per common prefix and part of one chunk. fn runs outside the
// store's lock. The values are shared and read-only.
func WalkNames[V any](s Ranger[V], sel Names, fn func(Name[V]) bool) {
	w := nameWalk[V]{sel: sel, fn: fn, pos: max(sel.After, below(sel.Prefix), below(sel.From)), chunk: 1}
	for !w.done {
		w.read(s)
	}
}

// NamePage is one page of an object listing.
type NamePage[V any] struct {
	Items    []V
	Prefixes []string

	// Last is the last name or common prefix of the page, and Next the first
	// name past it, "" when the listing ends here. A cloud whose page token is
	// exclusive resumes with After: Last, one whose token names the next
	// object with From: Next.
	Last, Next string
}

// PageNames returns the first limit items of the listing, names and common
// prefixes counted together. A limit of zero or less is an empty last page.
func PageNames[V any](s Ranger[V], sel Names, limit int) NamePage[V] {
	var p NamePage[V]

	if limit <= 0 {
		return p
	}

	WalkNames(s, sel, func(n Name[V]) bool {
		if len(p.Items)+len(p.Prefixes) == limit {
			p.Next = n.Key

			return false
		}

		if n.CommonPrefix != "" {
			p.Prefixes, p.Last = append(p.Prefixes, n.CommonPrefix), n.CommonPrefix
		} else {
			p.Items, p.Last = append(p.Items, n.Value), n.Key
		}

		return true
	})

	return p
}

// CommonPrefix returns the common prefix name is rolled up into: name up to
// and including the first delimiter after prefix, "" when there is none.
func CommonPrefix(name, prefix, delimiter string) string {
	if delimiter == "" {
		return ""
	}

	i := strings.Index(name[len(prefix):], delimiter)
	if i < 0 {
		return ""
	}

	return name[:len(prefix)+i+len(delimiter)]
}

// nameWalk is the state of WalkNames between two reads of the store.
type nameWalk[V any] struct {
	sel   Names
	fn    func(Name[V]) bool
	pos   string // the walk goes on after it
	last  string // the last common prefix handed out
	chunk int
	done  bool
}

// read visits up to one chunk of entries after pos. The chunk starts at one
// entry and grows while names follow each other, so a seek past a common
// prefix does not read names the next one skips again.
func (w *nameWalk[V]) read(s Ranger[V]) {
	seen, skipped := 0, false

	s.RangeFrom(w.pos, w.chunk, func(key string, v V) bool {
		seen++
		w.pos = key
		skipped = w.visit(key, v)

		return !w.done && !skipped && seen < w.chunk
	})

	switch {
	case skipped:
		w.chunk = 1
	case seen < w.chunk:
		w.done = true
	default:
		w.chunk = min(w.chunk*chunkGrowth, maxNameChunk)
	}
}

// visit hands key to fn when it is part of the listing. It reports whether
// the walk goes on past the names of a common prefix.
func (w *nameWalk[V]) visit(key string, v V) (skipped bool) {
	if !strings.HasPrefix(key, w.sel.Prefix) {
		w.done = key > w.sel.Prefix

		return false
	}

	if key < w.sel.From {
		return false
	}

	common := CommonPrefix(key, w.sel.Prefix, w.sel.Delimiter)
	if common == "" || (common != w.last && common > w.sel.After) {
		w.done = !w.fn(Name[V]{Key: key, CommonPrefix: common, Value: v})
	}

	if common == "" {
		return false
	}

	w.last = common
	w.pos = max(key, common+maxByte)

	return true
}

// below returns a string that sorts right before s, for a range that starts
// after a key but must include s: no UTF-8 name lies between the two.
func below(s string) string {
	if s == "" {
		return ""
	}

	head, last := s[:len(s)-1], s[len(s)-1]
	if last == 0 {
		return head
	}

	return head + string([]byte{last - 1}) + maxByte
}

// MergedKeys is the keys of two stores as one Ranger, each key once.
type MergedKeys[A, B any] struct {
	A Ranger[A]
	B Ranger[B]
}

// RangeFrom calls fn for each key either store holds, as Store.RangeFrom does
// for one. The value is always empty.
func (m MergedKeys[A, B]) RangeFrom(after string, chunk int, fn func(key string, _ struct{}) bool) {
	if chunk <= 0 {
		chunk = maxNameChunk
	}

	for {
		a, b := keysAfter(m.A, after, chunk), keysAfter(m.B, after, chunk)
		end := lastRead(chunk, a, b)

		keys := slices.Concat(a, b)
		slices.Sort(keys)

		for _, k := range slices.Compact(keys) {
			if end != "" && k > end {
				break
			}

			if !fn(k, struct{}{}) {
				return
			}
		}

		if end == "" {
			return
		}

		after = end
	}
}

// lastRead returns the last key up to which every store was read, "" when all
// of them were read to the end: past the last key of a full chunk, its store
// may hold more keys.
func lastRead(chunk int, reads ...[]string) string {
	end := ""

	for _, keys := range reads {
		if len(keys) == chunk && (end == "" || keys[chunk-1] < end) {
			end = keys[chunk-1]
		}
	}

	return end
}

// keysAfter returns up to n keys of s after the key after.
func keysAfter[V any](s Ranger[V], after string, n int) []string {
	keys := make([]string, 0, n)

	s.RangeFrom(after, n, func(k string, _ V) bool {
		keys = append(keys, k)

		return len(keys) < n
	})

	return keys
}
