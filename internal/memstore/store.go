// Package memstore provides a generic thread-safe in-memory key-value store.
package memstore

import (
	"encoding/json"
	"sort"
	"sync"
)

// Store is a generic thread-safe in-memory key-value store.
type Store[V any] struct {
	mu    sync.RWMutex
	items map[string]V
}

// New creates a new empty Store.
func New[V any]() *Store[V] {
	return &Store[V]{items: make(map[string]V)}
}

// Get retrieves a value by key. Returns the value and true if found.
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

	s.items[key] = value
}

// Delete removes a value by key. Returns true if the key was present.
func (s *Store[V]) Delete(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	_, ok := s.items[key]
	if ok {
		delete(s.items, key)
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

// All returns a copy of all items in the store.
func (s *Store[V]) All() map[string]V {
	s.mu.RLock()
	defer s.mu.RUnlock()

	result := make(map[string]V, len(s.items))

	for k, v := range s.items {
		result[k] = v
	}

	return result
}

// Update atomically reads, modifies, and writes a value. Returns false if key not found.
func (s *Store[V]) Update(key string, fn func(V) V) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	v, ok := s.items[key]
	if !ok {
		return false
	}

	s.items[key] = fn(v)

	return true
}

// UpdateOrDelete atomically applies fn to the value at key under the store
// lock, so the decision and the resulting mutation cannot be split by a
// concurrent writer. fn returns the replacement value and a keep flag: when keep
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

	if nv, keep := fn(v); keep {
		s.items[key] = nv
	} else {
		delete(s.items, key)
	}

	return true
}

// Any reports whether pred holds for some item, without copying the store.
// pred runs under the read lock and must not call back into the store.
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

	s.items[key] = value

	return true
}

// Clear removes all items from the store.
func (s *Store[V]) Clear() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.items = make(map[string]V)
}

// Filter returns all values matching the predicate.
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

// LoadSnapshot restores a store from Snapshot's output, Set-ing each value under
// the same key it was dumped with, so ids and any id-string cross-references
// survive. It merges onto whatever the store already holds (a fresh store is
// empty), leaving existing unrelated keys untouched.
func (s *Store[V]) LoadSnapshot(data []byte) error {
	var items map[string]V
	if err := json.Unmarshal(data, &items); err != nil {
		return err
	}

	for k, v := range items {
		s.Set(k, v)
	}

	return nil
}

// SortedValues returns the values ordered by their keys. List endpoints
// must iterate this instead of All(): map iteration order is random, and
// real cloud APIs return deterministic list ordering.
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
