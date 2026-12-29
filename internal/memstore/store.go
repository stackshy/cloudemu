// Package memstore provides a generic thread-safe in-memory key-value store.
package memstore

import (
	"encoding/json"
	"sort"
	"sync"
)

// Cloner is a stored value that copies itself deeply. internal/clonegen
// writes the method for the types listed in its types.txt.
type Cloner[V any] interface{ Clone() V }

// Store is a generic thread-safe in-memory key-value store.
//
// Values handed out by Get, All, Filter, Any, SortedValues, Page and the
// ranges are shared with the store and with every other reader: they are
// read-only. A write goes through Set, Update, UpdateOrDelete or Mutate. When
// V implements Cloner[V], Update, UpdateOrDelete and Mutate give fn a clone,
// so a reader never sees a value change under it.
type Store[V any] struct {
	mu      sync.RWMutex
	items   map[string]V
	clone   func(V) V // nil when V is not a Cloner
	idx     indexes[V]
	counter *Counter // nil unless WithCounter
}

// New creates a new empty Store. It checks once whether V implements
// Cloner[V].
func New[V any](opts ...Option) *Store[V] {
	return &Store[V]{items: make(map[string]V), clone: clonerOf[V](), counter: optionsOf(opts).counter}
}

// clonerOf returns V's Clone as a function, or nil when V has none.
func clonerOf[V any]() func(V) V {
	var zero V
	if _, ok := any(zero).(Cloner[V]); !ok {
		return nil
	}

	return func(v V) V { return any(v).(Cloner[V]).Clone() } //nolint:forcetypeassert // checked above for V
}

// copyOf returns the value a writer may edit: a clone for a Cloner, else v.
func copyOf[V any](clone func(V) V, v V) V {
	if clone == nil {
		return v
	}

	return clone(v)
}

// Get retrieves a value by key. Returns the value and true if found. The
// value is shared and read-only.
func (s *Store[V]) Get(key string) (V, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	v, ok := s.items[key]

	return v, ok
}

// Set stores a value at the given key.
func (s *Store[V]) Set(key string, value V) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.put(key, value)
}

// put stores v under key, keeps the key index and the views in step and counts
// the change. The caller holds the write lock.
func (s *Store[V]) put(key string, v V) {
	s.items[key] = v
	s.idx.put(key, v)
	s.counter.add()
}

// remove deletes key from the store, the key index and the views, and counts
// the change. The caller holds the write lock.
func (s *Store[V]) remove(key string) {
	delete(s.items, key)
	s.idx.remove(key)
	s.counter.add()
}

// Delete removes a value by key. Returns true if the key was present.
func (s *Store[V]) Delete(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	_, ok := s.items[key]
	if ok {
		s.remove(key)
	}

	return ok
}

// Has returns true if the key exists.
func (s *Store[V]) Has(key string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()

	_, ok := s.items[key]

	return ok
}

// Len returns the number of items in the store.
func (s *Store[V]) Len() int {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return len(s.items)
}

// Keys returns all keys in the store.
func (s *Store[V]) Keys() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()

	keys := make([]string, 0, len(s.items))

	for k := range s.items {
		keys = append(keys, k)
	}

	return keys
}

// All returns a new map of all items. The values are shared and read-only.
func (s *Store[V]) All() map[string]V {
	s.mu.RLock()
	defer s.mu.RUnlock()

	result := make(map[string]V, len(s.items))

	for k, v := range s.items {
		result[k] = v
	}

	return result
}

// Update atomically reads, modifies, and writes a value. fn gets a clone when
// V is a Cloner. Returns false if key not found.
func (s *Store[V]) Update(key string, fn func(V) V) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	v, ok := s.items[key]
	if !ok {
		return false
	}

	s.put(key, fn(copyOf(s.clone, v)))

	return true
}

// Mutate edits the value at key under the write lock: fn gets a pointer to a
// copy (a clone when V is a Cloner), and the copy replaces the stored value
// only when fn returns nil, so a failed edit keeps the old value. Readers
// holding the old value never see the edit. found is false, and fn is not
// called, when the key does not exist.
func (s *Store[V]) Mutate(key string, fn func(*V) error) (found bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	v, ok := s.items[key]
	if !ok {
		return false, nil
	}

	c := copyOf(s.clone, v)
	if err := fn(&c); err != nil {
		s.counter.addShared(s.clone == nil)

		return true, err
	}

	s.put(key, c)

	return true, nil
}

// UpdateOrDelete atomically applies fn to the value at key under the store
// lock, so the decision and the resulting mutation cannot be split by a
// concurrent writer. fn gets a clone when V is a Cloner. fn returns the
// replacement value and a keep flag: when keep
// is false the key is removed, otherwise the returned value is stored. Returns
// false if the key does not exist (fn is not called). This is the compare-and-
// act primitive for "delete this entry only if it still satisfies a predicate",
// where a plain Get-then-Delete would race.
func (s *Store[V]) UpdateOrDelete(key string, fn func(V) (V, bool)) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	v, ok := s.items[key]
	if !ok {
		return false
	}

	if nv, keep := fn(copyOf(s.clone, v)); keep {
		s.put(key, nv)
	} else {
		s.remove(key)
	}

	return true
}

// DeleteWhere removes every item match accepts, in one step under the store
// lock, and returns the removed keys. When match returns an error it removes
// nothing. match must not call back into the store or change the value.
func (s *Store[V]) DeleteWhere(match func(key string, value V) (bool, error)) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var keys []string

	for k, v := range s.items {
		ok, err := match(k, v)
		if err != nil {
			return nil, err
		}

		if ok {
			keys = append(keys, k)
		}
	}

	for _, k := range keys {
		s.remove(k)
	}

	return keys, nil
}

// Any reports whether pred holds for some item, without copying the store.
// pred runs under the read lock, must not call back into the store and must
// not change the value it is given.
func (s *Store[V]) Any(pred func(key string, value V) bool) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()

	for k, v := range s.items {
		if pred(k, v) {
			return true
		}
	}

	return false
}

// SetIfAbsent stores a value only if the key does not already exist. Returns true if set.
func (s *Store[V]) SetIfAbsent(key string, value V) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.items[key]; ok {
		return false
	}

	s.put(key, value)

	return true
}

// Clear removes all items from the store, drops the key index and empties the
// views.
func (s *Store[V]) Clear() {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.items) > 0 {
		s.counter.add()
	}

	s.items = make(map[string]V)
	s.idx.clear()
}

// Filter returns all values matching the predicate. The values are shared
// and read-only.
func (s *Store[V]) Filter(fn func(key string, value V) bool) map[string]V {
	s.mu.RLock()
	defer s.mu.RUnlock()

	result := make(map[string]V)

	for k, v := range s.items {
		if fn(k, v) {
			result[k] = v
		}
	}

	return result
}

// Snapshot serializes the whole store as a JSON object keyed by id
// (map[string]V), so a restore can reinstate every value under its exact key.
// Identity is preserved: the keys are the resource ids and round-trip unchanged.
// V must be JSON-serializable for the dump to be lossless: a value type with
// unexported data fields needs an exported snapshot form or custom JSON methods.
func (s *Store[V]) Snapshot() ([]byte, error) {
	return json.Marshal(s.All())
}

// LoadSnapshot restores a store from Snapshot's output, setting each value
// under the same key it was dumped with, so ids and any id-string
// cross-references survive. It merges onto whatever the store already holds
// (a fresh store is empty), leaving existing unrelated keys untouched, and
// drops the key index, which the next ordered read rebuilds. It reads the
// values with Decode.
func (s *Store[V]) LoadSnapshot(data []byte) error {
	var items map[string]V
	if err := Decode(data, &items); err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.idx.keys = nil

	for k, v := range items {
		s.put(k, v)
	}

	return nil
}

// SortedValues returns the values ordered by their keys. List endpoints
// must iterate this instead of All(): map iteration order is random, and
// real cloud APIs return deterministic list ordering. The values are shared
// and read-only.
func (s *Store[V]) SortedValues() []V {
	s.mu.RLock()
	keys := make([]string, 0, len(s.items))
	for k := range s.items {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	out := make([]V, 0, len(keys))
	for _, k := range keys {
		out = append(out, s.items[k])
	}
	s.mu.RUnlock()

	return out
}
