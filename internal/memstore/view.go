package memstore

// indexes are the orders of a store's values besides its map: the keys, and
// the views.
type indexes[V any] struct {
	keys  *btree // nil until the first ordered read by key
	views map[string]*view[V]
}

// put places the value v stored under key.
func (x *indexes[V]) put(key string, v V) {
	if x.keys != nil {
		x.keys.insert(key)
	}

	for _, w := range x.views {
		w.move(key, v)
	}
}

// remove forgets the value stored under key.
func (x *indexes[V]) remove(key string) {
	if x.keys != nil {
		x.keys.delete(key)
	}

	for _, w := range x.views {
		w.drop(key)
	}
}

// clear drops the key index and empties the views.
func (x *indexes[V]) clear() {
	x.keys = nil

	for name, w := range x.views {
		x.views[name] = newView(w.entryOf)
	}
}

// view is a second order of a store's values. The store keeps it in step
// under its own lock.
type view[V any] struct {
	entryOf func(key string, v V) (string, bool)
	tree    btree
	keys    map[string]string // entry -> store key
	entries map[string]string // store key -> entry
}

// move replaces the entry of the value under key by that of v.
func (w *view[V]) move(key string, v V) {
	now, in := w.entryOf(key, v)
	if was, had := w.entries[key]; had {
		if in && was == now {
			return
		}

		w.drop(key)
	}

	if in {
		w.tree.insert(now)
		w.keys[now], w.entries[key] = key, now
	}
}

// drop removes the entry of the value under key.
func (w *view[V]) drop(key string) {
	was, had := w.entries[key]
	if !had {
		return
	}

	w.tree.delete(was)
	delete(w.keys, was)
	delete(w.entries, key)
}

// AddView orders the store's values by entry as well as by key, over the
// values the store holds and every later write. entry returns the place of a
// value in the view, or false to leave it out; no two values may share one.
// It runs under the store's lock, must not call back into the store, and must
// depend on its arguments alone. A view of the same name is replaced. Clear
// empties the views and keeps them.
func (s *Store[V]) AddView(name string, entry func(key string, v V) (string, bool)) {
	s.mu.Lock()
	defer s.mu.Unlock()

	w := newView(entry)
	for k, v := range s.items {
		w.move(k, v)
	}

	if s.idx.views == nil {
		s.idx.views = map[string]*view[V]{}
	}

	s.idx.views[name] = w
}

func newView[V any](entry func(key string, v V) (string, bool)) *view[V] {
	return &view[V]{entryOf: entry, keys: map[string]string{}, entries: map[string]string{}}
}

// HasView reports whether the store has a view of that name.
func (s *Store[V]) HasView(name string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.idx.views[name] != nil
}

// DropView removes a view.
func (s *Store[V]) DropView(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	delete(s.idx.views, name)
}

// treeWalk is a walk of an index in a range's direction.
type treeWalk func(t *btree, from string, strict bool, fn func(key string) bool)

// RangeViewFrom is RangeFrom in the order of a view: fn gets each value with
// its entry, starting after the entry after. A view the store does not have
// holds nothing.
func (s *Store[V]) RangeViewFrom(name, after string, chunk int, fn func(entry string, v V) bool) {
	s.rangeView(name, after, chunk, fn, (*btree).ascend)
}

// RangeViewBefore is RangeViewFrom in reverse order.
func (s *Store[V]) RangeViewBefore(name, before string, chunk int, fn func(entry string, v V) bool) {
	s.rangeView(name, before, chunk, fn, (*btree).descend)
}

func (s *Store[V]) rangeView(name, from string, chunk int, fn func(entry string, v V) bool, walk treeWalk) {
	rangeChunks(from, chunk, fn, func(from string, strict bool, add func(entry string, v V) bool) {
		s.mu.RLock()
		defer s.mu.RUnlock()

		if w := s.idx.views[name]; w != nil {
			walk(&w.tree, from, strict, func(entry string) bool { return add(entry, s.items[w.keys[entry]]) })
		}
	})
}
