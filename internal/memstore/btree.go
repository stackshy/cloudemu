package memstore

import (
	"slices"
	"sort"
)

// btreeDegree is the minimum degree of the key index: every node but the
// root holds btreeDegree-1 to 2*btreeDegree-1 keys.
const btreeDegree = 32

const maxNodeKeys = 2*btreeDegree - 1

// btree is the ordered index of a Store's keys. The store builds it on the
// first ordered read and keeps it in step under its own lock, so the index
// has no lock of its own.
type btree struct {
	root *bnode
}

// bnode is one node: sorted keys and, in an inner node, one more child than
// keys. A leaf has no children.
type bnode struct {
	keys     []string
	children []*bnode
}

// buildIndex returns the index of the keys of items.
func buildIndex[V any](items map[string]V) *btree {
	keys := make([]string, 0, len(items))
	for k := range items {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	t := &btree{}
	for _, k := range keys {
		t.insert(k)
	}

	return t
}

func (n *bnode) leaf() bool { return n.children == nil }

// find returns the position of k in n's keys, or where it would go.
func (n *bnode) find(k string) (int, bool) {
	i := sort.SearchStrings(n.keys, k)

	return i, i < len(n.keys) && n.keys[i] == k
}

// insert adds k; a key already present stays once.
func (t *btree) insert(k string) {
	if t.root == nil {
		t.root = &bnode{keys: []string{k}}

		return
	}

	if len(t.root.keys) == maxNodeKeys {
		t.root = &bnode{children: []*bnode{t.root}}
		t.root.splitChild(0)
	}

	t.root.insert(k)
}

// insert adds k below n, which is not full. A full child is split before
// the descent, so a split never has to travel back up.
func (n *bnode) insert(k string) {
	for {
		i, found := n.find(k)
		if found {
			return
		}

		if n.leaf() {
			n.keys = slices.Insert(n.keys, i, k)

			return
		}

		if len(n.children[i].keys) == maxNodeKeys {
			n.splitChild(i)

			switch {
			case k == n.keys[i]:
				return
			case k > n.keys[i]:
				i++
			}
		}

		n = n.children[i]
	}
}

// splitChild splits n's full child i around its median key, which moves up
// into n.
func (n *bnode) splitChild(i int) {
	c := n.children[i]
	mid := btreeDegree - 1
	median := c.keys[mid]

	right := &bnode{keys: slices.Clone(c.keys[mid+1:])}
	clear(c.keys[mid:])
	c.keys = c.keys[:mid]

	if !c.leaf() {
		right.children = slices.Clone(c.children[mid+1:])
		clear(c.children[mid+1:])
		c.children = c.children[:mid+1]
	}

	n.keys = slices.Insert(n.keys, i, median)
	n.children = slices.Insert(n.children, i+1, right)
}

// delete removes k if it is present.
func (t *btree) delete(k string) {
	if t.root == nil {
		return
	}

	t.root.remove(k)

	if len(t.root.keys) == 0 {
		if t.root.leaf() {
			t.root = nil
		} else {
			t.root = t.root.children[0]
		}
	}
}

// remove deletes k below n. Every child it descends into first gets at
// least btreeDegree keys, so a removal never leaves a node short.
func (n *bnode) remove(k string) {
	for {
		i, found := n.find(k)

		switch {
		case n.leaf():
			if found {
				n.keys = slices.Delete(n.keys, i, i+1)
			}

			return
		case found && len(n.children[i].keys) >= btreeDegree:
			// Put k's predecessor in its place and remove that instead.
			k = n.children[i].max()
			n.keys[i] = k
			n = n.children[i]
		case found && len(n.children[i+1].keys) >= btreeDegree:
			k = n.children[i+1].min()
			n.keys[i] = k
			n = n.children[i+1]
		case found:
			n.merge(i)
			n = n.children[i]
		default:
			n = n.children[n.grow(i)]
		}
	}
}

// grow gives child i at least btreeDegree keys before a descent: it borrows
// a key from a sibling that can spare one, or merges with a sibling. It
// returns the index of the child that now covers the same keys.
func (n *bnode) grow(i int) int {
	c := n.children[i]
	if len(c.keys) >= btreeDegree {
		return i
	}

	switch last := len(n.children) - 1; {
	case i > 0 && len(n.children[i-1].keys) >= btreeDegree:
		left := n.children[i-1]
		end := len(left.keys) - 1
		c.keys = slices.Insert(c.keys, 0, n.keys[i-1])
		n.keys[i-1] = left.keys[end]
		left.keys = slices.Delete(left.keys, end, end+1)

		if !c.leaf() {
			end = len(left.children) - 1
			c.children = slices.Insert(c.children, 0, left.children[end])
			left.children = slices.Delete(left.children, end, end+1)
		}
	case i < last && len(n.children[i+1].keys) >= btreeDegree:
		right := n.children[i+1]
		c.keys = append(c.keys, n.keys[i])
		n.keys[i] = right.keys[0]
		right.keys = slices.Delete(right.keys, 0, 1)

		if !c.leaf() {
			c.children = append(c.children, right.children[0])
			right.children = slices.Delete(right.children, 0, 1)
		}
	case i < last:
		n.merge(i)
	default:
		i--
		n.merge(i)
	}

	return i
}

// merge folds the key between children i and i+1, and child i+1, into
// child i.
func (n *bnode) merge(i int) {
	j := i + 1
	c, right := n.children[i], n.children[j]
	c.keys = append(append(c.keys, n.keys[i]), right.keys...)
	c.children = append(c.children, right.children...)
	n.keys = slices.Delete(n.keys, i, j)
	n.children = slices.Delete(n.children, j, j+1)
}

func (n *bnode) max() string {
	for !n.leaf() {
		n = n.children[len(n.children)-1]
	}

	return n.keys[len(n.keys)-1]
}

func (n *bnode) min() string {
	for !n.leaf() {
		n = n.children[0]
	}

	return n.keys[0]
}

// ascend calls fn for each key in order, starting after `after` when strict
// is set and at the first key otherwise, until fn returns false. It costs
// O(log n) to find the start and O(1) per key after that.
func (t *btree) ascend(after string, strict bool, fn func(key string) bool) {
	if t.root != nil {
		t.root.ascend(after, strict, fn)
	}
}

func (n *bnode) ascend(after string, strict bool, fn func(key string) bool) bool {
	i := 0
	if strict {
		i = sort.Search(len(n.keys), func(j int) bool { return n.keys[j] > after })
	}

	if !n.leaf() && !n.children[i].ascend(after, strict, fn) {
		return false
	}

	for ; i < len(n.keys); i++ {
		if !fn(n.keys[i]) {
			return false
		}

		if !n.leaf() && !n.children[i+1].ascend(after, strict, fn) {
			return false
		}
	}

	return true
}

// descend calls fn for each key in reverse order, starting before `before`
// when strict is set and at the last key otherwise, until fn returns false.
// It costs O(log n) to find the start and O(1) per key after that.
func (t *btree) descend(before string, strict bool, fn func(key string) bool) {
	if t.root != nil {
		t.root.descend(before, strict, fn)
	}
}

func (n *bnode) descend(before string, strict bool, fn func(key string) bool) bool {
	i := len(n.keys)
	if strict {
		i = sort.Search(len(n.keys), func(j int) bool { return n.keys[j] >= before })
	}

	if !n.leaf() && !n.children[i].descend(before, strict, fn) {
		return false
	}

	for i--; i >= 0; i-- {
		if !fn(n.keys[i]) {
			return false
		}

		if !n.leaf() && !n.children[i].descend(before, strict, fn) {
			return false
		}
	}

	return true
}
