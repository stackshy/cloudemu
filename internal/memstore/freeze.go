package memstore

import (
	"encoding/json"
	"iter"
	"maps"
)

// View is what a Store held at one moment. It is a list, not a map, because
// writers wait while it is made and a list takes a fraction of the time. The
// values are shared and read-only.
type View[V any] struct {
	keys   []string
	values []V
}

// View returns a view of the store that later writes do not change, as long as
// they replace values whole.
func (s *Store[V]) View() View[V] {
	s.mu.RLock()
	defer s.mu.RUnlock()

	v := View[V]{keys: make([]string, 0, len(s.items)), values: make([]V, 0, len(s.items))}

	for key, value := range s.items {
		v.keys = append(v.keys, key)
		v.values = append(v.values, value)
	}

	return v
}

// Len returns the number of values.
func (v View[V]) Len() int { return len(v.keys) }

// All yields the values with their keys, in no order.
func (v View[V]) All() iter.Seq2[string, V] {
	return func(yield func(string, V) bool) {
		for i, key := range v.keys {
			if !yield(key, v.values[i]) {
				return
			}
		}
	}
}

// MarshalJSON writes the values as an object keyed by id.
func (v View[V]) MarshalJSON() ([]byte, error) { return json.Marshal(maps.Collect(v.All())) }

// Frozen is what a Store held at one moment, as a field of a service's saved
// state. Its JSON is that of Snapshot, made only when the state is encoded. The
// zero Frozen stands for a store that was not saved; tag the field omitzero.
type Frozen struct {
	items any             // the View[V] or map[string]V of a Freeze, nil in a decoded one
	raw   json.RawMessage // the JSON a decoded one came from
}

// Freeze returns a view of the store that later writes do not change. Values
// with a Clone are shared, because writers replace them whole, so their size
// does not matter. Others may be edited in place and are copied.
func (s *Store[V]) Freeze() Frozen {
	if s.clone != nil {
		return Frozen{items: s.View()}
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	return Frozen{items: CloneTree(s.items)}
}

// Thaw loads the values of a decoded Frozen, as LoadSnapshot does. One of no
// store changes nothing.
func (s *Store[V]) Thaw(f Frozen) error {
	if len(f.raw) == 0 {
		return nil
	}

	return s.LoadSnapshot(f.raw)
}

// IsZero reports a Frozen of no store.
func (f Frozen) IsZero() bool { return f.items == nil && f.raw == nil }

// MarshalJSON writes the values as an object keyed by id.
func (f Frozen) MarshalJSON() ([]byte, error) {
	if f.items != nil {
		return json.Marshal(f.items)
	}

	return json.Marshal(f.raw)
}

// UnmarshalJSON keeps the JSON for Thaw, which knows the type of the values.
func (f *Frozen) UnmarshalJSON(b []byte) error {
	f.raw = append(f.raw[:0], b...)

	return nil
}
